package account

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
)

const deviceProfilePath = "/v1/device/profile"
const profileSharingPath = deviceProfilePath + "/sharing"

var ErrProfileChanged = errors.New("共享设置已变化，请刷新后重试")

// SetDeviceProfileSharing changes only the calling device's visibility.
// No hardware, login identity or peer ID is sent in this request.
func (c *Client) SetDeviceProfileSharing(ctx context.Context, token string, change ProfileSharing) (ProfileSharing, error) {
	var receipt json.RawMessage
	if err := c.callBounded(ctx, http.MethodPut, profileSharingPath, token, change, &receipt, maxProfileRequest); err != nil {
		return ProfileSharing{}, err
	}
	out, ok := decodeProfileSharing(receipt)
	if !ok || out.Enabled != change.Enabled || out.Revision < change.Revision || out.Revision-change.Revision > 1 {
		return ProfileSharing{}, ErrService
	}
	return out, nil
}

// ReportDeviceProfile replaces this login's private diagnostic report. It
// neither grants nor revokes same-account visibility of the summary.
func (c *Client) ReportDeviceProfile(ctx context.Context, token string, profile DeviceProfile) error {
	p, ok := profile.normalized()
	if !ok {
		return errors.New("设备档案格式无效")
	}
	return c.call(ctx, http.MethodPut, deviceProfilePath, token, p, nil)
}
