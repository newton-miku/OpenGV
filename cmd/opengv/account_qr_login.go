package main

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	"github.com/skip2/go-qrcode"

	"opengv/internal/account"
	"opengv/internal/desktopui"
)

// Optional on older account backends. The actual server may still decline
// the first request; nothing probes it until the user chooses QR login.
type qrLoginAPI interface {
	StartQRLogin(context.Context, string, string) (account.QRLoginTicket, error)
	PollQRLogin(context.Context, account.QRLoginTicket) (account.QRLoginState, error)
	RedeemQRLogin(context.Context, account.QRLoginTicket, string) (account.LoginResult, error)
	CancelQRLogin(context.Context, account.QRLoginTicket) error
}

type qrLoginRun struct {
	c    *accountController
	api  qrLoginAPI
	ctx  context.Context
	view *desktopui.QRLogin
}

const (
	qrExpired     = "二维码已过期，请刷新二维码。"
	qrUnavailable = "扫码登录暂不可用，请稍后重试或使用密码登录。"
	qrUnknown     = "未能确认登录结果。请在手机端刷新设备列表核对。必要时，在已登录同一账号的手机或另一台电脑上对本机选择“让设备退出登录”。"
)

func (c *accountController) startQRLogin(api qrLoginAPI) {
	if c.ctx.Err() != nil || c.token != "" || c.installation == nil {
		return
	}
	ctx, stop := context.WithCancel(c.ctx)
	view := c.page.BeginQRLogin(stop)
	if view == nil {
		stop()
		return
	}
	c.stopRestore()
	r := &qrLoginRun{c, api, ctx, view}
	c.authWorkers.Go(r.run)
}

func (r *qrLoginRun) post(f func()) {
	if r.ctx.Err() != nil {
		return
	}
	r.c.publish(func() {
		if r.ctx.Err() == nil && r.c.page.QRLogin == r.view {
			f()
		}
	})
}

func (r *qrLoginRun) end(message string) {
	r.post(func() {
		r.view.End(message)
		r.c.guestDisplay.retryIfUnknown()
	})
}

// Only known, local strings are safe to show. In particular a ticket 401
// says nothing about any remembered account on this computer.
func qrLoginMessage(err error, fallback string) string {
	for _, known := range []error{account.ErrQRLoginUnavailable, account.ErrQRLoginInvalid, account.ErrBusy, account.ErrPolicyBlocked, account.ErrDeviceLimit} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	if errors.Is(err, account.ErrSession) || errors.Is(err, account.ErrQRLoginGone) {
		return account.ErrQRLoginGone.Error()
	}
	return fallback
}

func (r *qrLoginRun) startTicket(installation, name string) (account.QRLoginTicket, time.Time, error) {
	if api, ok := r.api.(interface {
		StartQRLoginWithDeadline(context.Context, string, string) (account.QRLoginTicket, time.Time, error)
	}); ok {
		return api.StartQRLoginWithDeadline(r.ctx, installation, name)
	}
	// Older adapters only provide an absolute expiry.
	ticket, err := r.api.StartQRLogin(r.ctx, installation, name)
	return ticket, ticket.ExpiresAt, err
}

// Check the same local deadline as the countdown even if the cancellation
// timer has not fired yet. The ticket's wire timestamp may use a skewed clock.
func qrLoginActive(ctx context.Context) bool {
	expires, ok := ctx.Deadline()
	return ctx.Err() == nil && (!ok || time.Now().Before(expires))
}

// The private ticket never leaves this worker. Cancel even after approval,
// using a short, separate context since the original is usually already done.
func (r *qrLoginRun) run() {
	installation, err := r.c.installation()
	if r.ctx.Err() != nil {
		return
	}
	if err != nil {
		r.end("读取或保存本机设备标识失败，请检查应用配置目录后重试。")
		return
	}
	name := strings.TrimSpace(r.c.deviceName)
	ticket, expires, err := r.startTicket(installation, name)
	if err != nil {
		r.end(qrLoginMessage(err, qrUnavailable))
		return
	}
	consumed := false
	defer func() {
		if !consumed {
			cleanup, stop := context.WithTimeout(context.Background(), 2*time.Second)
			defer stop()
			_ = r.api.CancelQRLogin(cleanup, ticket)
		}
	}()

	ctx, stop := context.WithDeadline(r.ctx, expires)
	defer stop()
	if !qrLoginActive(ctx) {
		r.end(qrExpired)
		return
	}
	payload := ticket.Payload
	qr, err := qrcode.New(payload, qrcode.Medium)
	if err != nil {
		r.end("生成二维码失败，请使用密码登录。")
		return
	}
	img := qr.Image(-4) // four pixels per module, including the quiet zone
	r.post(func() {
		if qrLoginActive(ctx) {
			r.view.Show(img, name, payload, expires)
		}
	})

	for {
		select {
		case <-ctx.Done():
			r.end(qrExpired)
			return
		case <-time.After(account.QRLoginPollInterval):
		}
		state, err := r.api.PollQRLogin(ctx, ticket)
		switch {
		case !qrLoginActive(ctx):
			r.end(qrExpired)
			return
		case errors.Is(err, account.ErrService):
			// Only a read may be retried. Keep the same absolute expiry.
			continue
		case err != nil:
			r.end(qrLoginMessage(err, qrUnavailable))
			return
		case state == account.QRLoginRejected:
			consumed = true // rejection is consumed by the terminal poll
			r.end("手机已拒绝本次登录。")
			return
		case state == account.QRLoginApproved:
			consumed = r.confirm(ctx, ticket)
			return
		}
	}
}

// Polling stops at approval. Each prompt accepts one explicit submission;
// only an unambiguous wrong-code response permits a fresh prompt on this ticket.
func (r *qrLoginRun) confirm(ctx context.Context, ticket account.QRLoginTicket) bool {
	message := ""
	for {
		input := make(chan string, 1)
		prompt := message
		r.post(func() {
			if qrLoginActive(ctx) {
				r.view.Confirm(prompt, func(code string) { input <- code })
			}
		})
		select {
		case <-ctx.Done():
			r.end(qrExpired)
			return false
		case code := <-input:
			if !qrLoginActive(ctx) {
				r.end(qrExpired)
				return false
			}
			// The broker may already have issued a session. Give this one
			// request its normal HTTP timeout even if the UI or ticket expires.
			submitCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
			result, err := r.api.RedeemQRLogin(submitCtx, ticket, code)
			stop()
			switch {
			case err == nil:
				r.commit(ctx, result)
				return true
			case errors.Is(err, account.ErrQRLoginCode):
				if !qrLoginActive(ctx) {
					r.end(qrExpired)
					return false
				}
				message = account.ErrQRLoginCode.Error()
				continue
			default:
				r.end(qrLoginMessage(err, qrUnknown))
			}
			return false
		}
	}
}

// Hand off to the normal login path only if the UI still owns this attempt.
// Closing the window can discard a queued update entirely. In that case the
// worker wins the claim and signs out just the otherwise orphaned new token.
func (r *qrLoginRun) commit(ctx context.Context, result account.LoginResult) {
	var claimed atomic.Bool
	expires := result.ExpiresAt
	c := r.c
	r.post(func() {
		if !qrLoginActive(ctx) {
			return // the worker reports expiry after cleaning up the session
		}
		if !time.Now().Before(expires) || c.token != "" || c.page.Busy {
			r.view.End(qrUnknown)
			return
		}
		if claimed.CompareAndSwap(false, true) {
			c.page.Busy = true
			c.page.CancelQRLogin() // removes all QR controls and wakes this worker
		}
	})
	<-ctx.Done()
	if claimed.CompareAndSwap(false, true) {
		cleanup, stop := context.WithTimeout(context.Background(), 2*time.Second)
		defer stop()
		// Only ticket expiry can leave this attempt visible. A replacement
		// page or a closed window must never receive the old outcome.
		if err := c.api.Logout(cleanup, result.Token); err != nil && !errors.Is(err, account.ErrSession) {
			r.end(qrUnknown)
		} else {
			r.end(qrExpired)
		}
		return
	}
	saveErr := c.remember(result)
	c.publish(func() {
		c.page.Busy = false
		c.finishLogin(result, saveErr)
	})
}
