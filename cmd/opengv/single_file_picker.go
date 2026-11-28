package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sync/atomic"

	"github.com/egoist/mygo"
	"opengv/internal/singlefile"
)

var (
	errPickerBusy      = errors.New("请先关闭已打开的文件选择窗口")
	errPickerDismissed = errors.New("已取消选择文件")
)

type fileChoiceDialogs interface {
	Open(mygo.OpenDialogOptions) ([]string, error)
	Save(mygo.SaveDialogOptions) (string, error)
}

// One picker per owner window, shared by its send and receive actions. The
// caller runs on a worker with the context of the particular file request.
// No picker action creates a network session or enumerates a peer directory.
type singleFilePicker struct {
	owner   *mygo.Window
	dialogs fileChoiceDialogs
	busy    atomic.Bool
}

func newSingleFilePicker(owner *mygo.Window) *singleFilePicker {
	return &singleFilePicker{owner: owner, dialogs: mygo.Dialog}
}

// Only the worker waiting on this call can use the returned path. A native
// dialog may remain on screen after revocation: keep its slot until the OS
// returns, but never let the late response touch a file or another request.
func (p *singleFilePicker) choosePath(ctx context.Context, show func() (string, error)) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if p == nil || p.owner == nil || p.dialogs == nil {
		return "", errors.New("文件选择窗口未就绪")
	}
	if !p.busy.CompareAndSwap(false, true) {
		return "", errPickerBusy
	}
	type answer struct {
		path string
		err  error
	}
	result := make(chan answer, 1)
	go func() {
		var a answer
		if a.err = ctx.Err(); a.err == nil {
			a.path, a.err = show()
		}
		p.busy.Store(false)
		result <- a
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case a := <-result:
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if a.err != nil {
			return "", a.err
		}
		if a.path == "" {
			return "", errPickerDismissed
		}
		return a.path, nil
	}
}

func (p *singleFilePicker) chooseSource(ctx context.Context) (*singlefile.Source, error) {
	path, err := p.choosePath(ctx, func() (string, error) {
		paths, err := p.dialogs.Open(mygo.OpenDialogOptions{Parent: p.owner, Title: "选择要发送的一个文件", ButtonLabel: "选择文件"})
		if err != nil || len(paths) == 0 {
			return "", err
		}
		if len(paths) != 1 {
			return "", fmt.Errorf("请选择一个文件：%w", fs.ErrInvalid)
		}
		return paths[0], nil
	})
	if err != nil {
		return nil, err
	}
	return singlefile.OpenSource(ctx, path)
}

func (p *singleFilePicker) chooseDestination(ctx context.Context, o singlefile.Offer) (*singlefile.Receiver, error) {
	if err := o.Validate(); err != nil {
		return nil, err
	}
	path, err := p.choosePath(ctx, func() (string, error) {
		// The offer is display-only, even after validation. Never seed DefaultPath
		// from a peer, and do not use Dialog.SaveCopy (it overwrites its target).
		return p.dialogs.Save(mygo.SaveDialogOptions{Parent: p.owner, Title: fmt.Sprintf("接收 %s（%d 字节）· 另存为新文件", o.Name, o.Size), ButtonLabel: "选择保存位置"})
	})
	if err != nil {
		return nil, err
	}
	return singlefile.NewReceiver(ctx, path, o)
}
