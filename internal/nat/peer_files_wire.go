package nat

import (
	"encoding/binary"
	"errors"

	"opengv/internal/singlefile"
)

// An invitation is for exactly one file on one reliable, ordered SCTP stream.
// No wire message contains a source or destination path. The receiver creates
// the grant token only after the user has chosen a local destination.
const (
	fileSignalDomain = "OpenGV paired single file / 1"
	fileTokenLen     = 16
	fileBlock        = (16 << 10) - 1 - fileTokenLen
	fileWindow       = 16 // bound in-flight content to less than 256 KiB
	fileOfferHeader  = 1 + 8 + 32
)

const (
	fileOffer byte = iota + 1
	fileGrant
	fileBytes
	fileFinish
	fileSaved
	fileReceiptSeen
	fileAbort
)

var (
	ErrFileClosed      = errors.New("文件连接已关闭")
	ErrFileUnconfirmed = errors.New("未收到对方的保存回执，文件是否已保存尚未确认")
	errFileProtocol    = errors.New("文件传输消息不符合当前会话")
	errFileUsed        = errors.New("此文件连接不支持该操作或已使用")
)

type fileToken [fileTokenLen]byte

func encodeFileOffer(o singlefile.Offer) ([]byte, error) {
	if err := o.Validate(); err != nil {
		return nil, err
	}
	b := make([]byte, fileOfferHeader+len(o.Name))
	b[0] = fileOffer
	binary.BigEndian.PutUint64(b[1:9], uint64(o.Size))
	copy(b[9:fileOfferHeader], o.SHA256[:])
	copy(b[fileOfferHeader:], o.Name)
	return b, nil
}

func decodeFileOffer(b []byte) (singlefile.Offer, error) {
	if len(b) <= fileOfferHeader || len(b) > fileOfferHeader+255 || b[0] != fileOffer {
		return singlefile.Offer{}, errFileProtocol
	}
	o := singlefile.Offer{Size: int64(binary.BigEndian.Uint64(b[1:9])), Name: string(b[fileOfferHeader:])}
	copy(o.SHA256[:], b[9:fileOfferHeader])
	return o, o.Validate()
}

func fileControl(kind byte, t fileToken, at int64) []byte {
	n := 1 + fileTokenLen
	if kind == fileGrant {
		n += 8
	}
	b := make([]byte, n)
	b[0] = kind
	copy(b[1:], t[:])
	if kind == fileGrant {
		binary.BigEndian.PutUint64(b[1+fileTokenLen:], uint64(at))
	}
	return b
}

// Reject wrong-direction, textual, oversized and unknown records before copying
// from the transport. Stateful ordering, offsets and tokens are checked later.
func validFileRecord(b []byte, sender bool) bool {
	if len(b) == 0 {
		return false
	}
	n := len(b)
	switch b[0] {
	case fileAbort:
		return n == 1
	case fileOffer:
		return !sender && n > fileOfferHeader && n <= fileOfferHeader+255
	case fileGrant:
		return sender && n == 1+fileTokenLen+8
	case fileBytes:
		return !sender && n > 1+fileTokenLen && n <= 1+fileTokenLen+fileBlock
	case fileFinish, fileReceiptSeen:
		return !sender && n == 1+fileTokenLen
	case fileSaved:
		return sender && n == 1+fileTokenLen+32
	default:
		return false
	}
}
