package account

import (
	"context"
	"errors"
	"net/http"
)

const deviceProfilePath = "/v1/device/profile"

// ReportDeviceProfile sends a full, explicitly shared snapshot for the
// current bearer only. It is never part of login, a lease renewal or a poll.
func (c *Client) ReportDeviceProfile(ctx context.Context, token string, profile DeviceProfile) error {
	p, ok := profile.normalized()
	if !ok {
		return errors.New("设备档案格式无效")
	}
	return c.call(ctx, http.MethodPut, deviceProfilePath, token, p, nil)
}
