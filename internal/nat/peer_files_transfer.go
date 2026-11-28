package nat

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"time"

	"opengv/internal/singlefile"
)

// Send starts with display metadata only. An authenticated receiver grants a
// window of content only after choosing a destination. No source or destination
// path crosses this channel. Each peer and each source represent a single use.
func (p *FilePeer) Send(parent context.Context, src *singlefile.Source) (err error) {
	if !p.sender || src == nil || !p.used.CompareAndSwap(false, true) {
		return errFileUsed
	}
	ctx, end := p.operation(parent)
	defer end()
	defer func() {
		if err != nil {
			p.abort()
		}
	}()
	o := src.Offer()
	offer, err := encodeFileOffer(o)
	if err != nil {
		return err
	}
	if err = p.wait(ctx, p.ready); err != nil {
		return err
	}
	if err = p.send(ctx, offer); err != nil {
		return err
	}
	var token fileToken
	var pos int64
	var block [1 + fileTokenLen + fileBlock]byte
	block[0] = fileBytes
	for {
		grant, e := p.read(ctx)
		if e != nil {
			return e
		}
		if grant[0] != fileGrant || binary.BigEndian.Uint64(grant[1+fileTokenLen:]) != uint64(pos) {
			return errFileProtocol
		}
		granted := fileToken(grant[1 : 1+fileTokenLen])
		if granted == (fileToken{}) {
			return errFileProtocol
		}
		if pos == 0 {
			token = granted
			copy(block[1:], token[:])
		} else if granted != token {
			return errFileProtocol
		}
		for n := 0; n < fileWindow && pos < o.Size; n++ {
			if e = p.check(ctx); e != nil {
				return e
			}
			want := int(min(int64(fileBlock), o.Size-pos))
			b := block[:1+fileTokenLen+want]
			if _, e = io.ReadFull(src, b[1+fileTokenLen:]); e != nil {
				return e
			}
			if e = p.send(ctx, b); e != nil {
				return e
			}
			pos += int64(want)
		}
		if pos == o.Size {
			break
		}
	}
	// A source can be truncated, replaced or extended while it is selected.
	// Only the pinned Source decides whether what was read is still its snapshot.
	var extra [1]byte
	if n, e := src.Read(extra[:]); n != 0 || e != io.EOF {
		if e != nil && e != io.EOF {
			return e
		}
		return singlefile.ErrIntegrity
	}
	if err = p.send(ctx, fileControl(fileFinish, token, 0)); err != nil {
		return err
	}
	saved, e := p.read(ctx)
	if e != nil {
		return errors.Join(ErrFileUnconfirmed, e)
	}
	if saved[0] != fileSaved || fileToken(saved[1:1+fileTokenLen]) != token || !bytes.Equal(saved[1+fileTokenLen:], o.SHA256[:]) {
		return errors.Join(ErrFileUnconfirmed, errFileProtocol)
	}
	// The matching receipt proves peer-reported commit, regardless of whether
	// our best-effort acknowledgement reaches a receiver which is closing.
	_ = p.send(ctx, fileControl(fileReceiptSeen, token, 0))
	return nil
}

// Receive calls choose for display and an independent local save decision. A
// chooser must honor ctx (including cancellation while its dialog is open),
// and construct the Receiver for the given Offer, never a peer-provided path.
func (p *FilePeer) Receive(parent context.Context, choose func(context.Context, singlefile.Offer) (*singlefile.Receiver, error)) (err error) {
	if p.sender || choose == nil || !p.used.CompareAndSwap(false, true) {
		return errFileUsed
	}
	ctx, end := p.operation(parent)
	defer end()
	defer func() {
		if err != nil {
			p.abort()
		}
	}()
	if err = p.wait(ctx, p.ready); err != nil {
		return err
	}
	m, err := p.read(ctx)
	if err != nil {
		return err
	}
	o, err := decodeFileOffer(m)
	if err != nil {
		return err
	}
	dst, err := choose(ctx, o)
	if dst != nil {
		defer dst.Close()
	}
	if err != nil {
		return err
	}
	if dst == nil {
		return errors.New("未选择本机保存位置")
	}
	if err = p.check(ctx); err != nil {
		return err
	}
	var token fileToken
	for token == (fileToken{}) {
		if _, err = rand.Read(token[:]); err != nil {
			return err
		}
	}
	p.rxToken.Store(&token)
	defer p.rxToken.Store(nil)
	var pos int64
	for {
		if err = p.send(ctx, fileControl(fileGrant, token, pos)); err != nil {
			return err
		}
		for n := 0; n < fileWindow && pos < o.Size; n++ {
			frame, e := p.read(ctx)
			if e != nil {
				return e
			}
			want := int(min(int64(fileBlock), o.Size-pos))
			if frame[0] != fileBytes || len(frame) != 1+fileTokenLen+want {
				return errFileProtocol
			}
			wrote, e := dst.Write(frame[1+fileTokenLen:])
			if e != nil {
				return e
			}
			if wrote != want {
				return io.ErrShortWrite
			}
			pos += int64(wrote)
		}
		if pos == o.Size {
			break
		}
	}
	m, err = p.read(ctx)
	if err != nil {
		return err
	}
	if m[0] != fileFinish {
		return errFileProtocol
	}
	if err = p.check(ctx); err != nil {
		return err
	}
	if err = dst.Commit(); err != nil {
		return err
	}
	// From here on this endpoint knows the selected destination was saved. A
	// lost receipt changes sender certainty, not that local filesystem result.
	receipt := append(fileControl(fileSaved, token, 0), o.SHA256[:]...)
	if p.send(ctx, receipt) == nil {
		ackCtx, stop := context.WithTimeout(ctx, 5*time.Second)
		defer stop()
		reply, e := p.read(ackCtx)
		if e != nil || reply[0] != fileReceiptSeen {
			p.Close()
		}
	} else {
		p.Close()
	}
	return nil
}
