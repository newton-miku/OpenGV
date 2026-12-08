package desktopcore

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestAVCGateRejectsWithoutIDR(t *testing.T) {
	var g AVCGate
	if f, need := g.Feed([]byte{0, 0, 1, 0x67, 0x42, 0, 0}); f != nil || !need {
		t.Fatal("accepted incomplete SPS")
	}
}
func TestAVCGateLostRetainsParameters(t *testing.T) {
	var g AVCGate
	// Standard baseline SPS/PPS, followed by a minimally valid IDR slice.
	sps := []byte{0, 0, 1, 0x67, 0x42, 0xc0, 0x1f, 0xda, 0x01, 0x40, 0x16, 0xec, 0x04, 0x40, 0, 0, 3, 0, 0x40, 0, 0, 0x0f, 0x23, 0xc5, 0x8b, 0x65}
	pps := []byte{0, 0, 1, 0x68, 0xce, 0x3c, 0x80}
	idr := []byte{0, 0, 1, 0x65, 0x88, 0x84}
	if f, _ := g.Feed(append(append([]byte{}, sps...), pps...)); f != nil {
		t.Fatal("parameter-only AU emitted")
	}
	f, need := g.Feed(idr)
	if f == nil || need || !f.Key {
		t.Fatalf("IDR rejected: frame=%v need=%v", f, need)
	}
	g.Lost()
	if f, need = g.Feed([]byte{0, 0, 1, 0x41, 0x9a}); f != nil || !need {
		t.Fatal("non-IDR passed after loss")
	}
	f, need = g.Feed(idr)
	if f == nil || need || !f.Key {
		t.Fatal("retained parameters did not recover")
	}
}

// Header-only bitstream vectors: baseline SPS id 3 codes 160x96, cropped to
// 158x92; PPS id 4 names SPS 3. Pixel decoding is tested by the bridge.
func TestAVCReferencesAndCropping(t *testing.T) {
	hexAU := func(s string) []byte {
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	s := hexAU("000000016742001e25a0a37ab4")
	s2 := hexAU("000000016742001e25a0937f40")
	large := hexAU("000000016742001e25a0020137f4")
	crop := hexAU("000000016742001e25a0a37814b4")
	p := hexAU("00000168290e3c80")
	p2 := hexAU("000001682b38f2")
	idr := hexAU("00000165b2c0")
	dep := hexAU("00000141cb")
	bad := hexAU("00000165b340")
	diff := hexAU("000001654cd0")
	later := hexAU("000001654cb0")
	join := func(b ...[]byte) []byte { return bytes.Join(b, nil) }
	var g AVCGate
	drop := func(au []byte) {
		t.Helper()
		if f, need := g.Feed(au); f != nil || !need {
			t.Fatalf("accepted %x or did not request IDR", au[:min(len(au), 20)])
		}
	}
	start := func() {
		t.Helper()
		g = AVCGate{}
		drop(s)
		drop(p)
		f, need := g.Feed(idr)
		if f == nil || need || !f.Key || f.Width != 158 || f.Height != 92 || !bytes.Equal(f.SPS, s) || !bytes.Equal(f.PPS, append([]byte{0}, p...)) {
			t.Fatal("did not emit matching standalone cropped CSD")
		}
		f.SPS[4] = 0
		f.PPS[4] = 0
		f.Data[0] = 255
	}
	start()
	if f, need := g.Feed(dep); need || f == nil || f.Key || len(f.SPS) != 0 {
		t.Fatal("valid dependent rejected or carried CSD")
	}
	g.Lost()
	drop(dep)
	if f, need := g.Feed(join(idr, later)); need || f == nil || !bytes.Equal(f.SPS, s) || !bytes.Equal(f.PPS, append([]byte{0}, p...)) {
		t.Fatal("loss or caller mutation corrupted retained CSD")
	}
	for _, au := range [][]byte{join(idr, s, p), join(s, p, dep, idr), join(s, p, idr, diff), join(s, p, bad), join(s, p2, idr), join(s, p, dep), join(large, p, idr), join(crop, p, idr), join(bytes.Repeat([]byte{0, 0, 1, 9, 16}, maxAVCNALs), s, p, idr), append(bytes.Clone(s), bytes.Repeat([]byte{255}, maxAVCParam)...)} {
		g = AVCGate{}
		drop(au)
	}
	start()
	drop(s2)
	drop(dep)
	if f, need := g.Feed(idr); need || f == nil || f.Width != 144 || f.Height != 96 {
		t.Fatal("IDR did not activate replacement SPS")
	}
	start()
	drop([]byte{0, 0, 1, 0x68, 0xff})
	drop(idr)
	g = AVCGate{}
	drop(idr)
}
