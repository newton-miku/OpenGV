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

func avcReadbackPair(a, b []byte) bool {
	p := AVCReadbackPPS(a)
	return p >= 0 && p == AVCReadbackPPS(b)
}

// Synthetic slices use a four-bit frame_num and PPS 0 unless noted.
// Positive vectors use the minimum CAVLC skip-run tail, not decoded pictures.
func TestAVCReadbackPair(t *testing.T) {
	const (
		p   = "00000141e22a"     // first_mb 0, slice_type 0, frame 1
		p5  = "00000001419a42a0" // first_mb 0, slice_type 5, frame 2
		mb1 = "00000141588a80"   // first_mb 1, frame 1
		aud = "000000010930"
	)
	for _, tc := range []struct {
		name, a, b string
		want       bool
	}{
		{"P and all-P", p, p5, true},
		{"multi-slice", p + "000001414688a8", p5 + "00000141590a80", true},
		{"initial AUD and padding", aud + p + "0000", "00000109f0" + p5, true},
		{"other P-compatible AUDs", "0000010950" + p, "00000109d0" + p5, true},
		{"non-reference P", "00000101e254", p5, true},
		{"PPS 255", "00000141c020022a", "0000014198020042a0", true},
		{"escaped payload", p + "00000302", p5, true},

		{"both empty", "", "", false},
		{"no picture", aud, p5, false},
		{"no start code", "41e22a", p5, false},
		{"leading junk", "ff" + p, p5, false},
		{"empty NAL", p + "000001" + mb1, p5, false},
		{"trailing start code", p + "00000001", p5, false},
		{"forbidden bit", "000001c1e22a", p5, false},
		{"header only", "00000141", p5, false},
		{"truncated UE", "00000141c0", p5, false},
		{"P prefix only", "00000141e0", p5, false},
		{"truncated frame number", "000001419a", p5, false},
		{"early stop bit", "00000141e280", p5, false},
		{"escaped zero padding only", "00000141e0000003", p5, false},
		{"truncated second slice", p + "00000141588a", p5, false},
		{"bad emulation prevention", p + "00000304", p5, false},

		{"I-only AUD", "0000010910" + p, p5, false},
		{"bad AUD stop bit", "0000010931" + p, p5, false},
		{"duplicate AUD", aud + aud + p, p5, false},
		{"late AUD", p + aud + mb1, p5, false},
		{"SPS", "0000016742c01f" + p, p5, false},
		{"PPS", p + "00000168ce3c80", p5, false},
		{"SEI", p + "0000010680", p5, false},
		{"end of sequence", p + "0000010a80", p5, false},
		{"filler", p + "0000010cff80", p5, false},
		{"data partition", "00000142e22a", p5, false},
		{"IDR", "000001658884", p5, false},
		{"mixed IDR", p + "00000165588a80", p5, false},
		{"B", "00000141a88a80", p5, false},
		{"non-IDR I", "00000141b88a80", p5, false},
		{"SP", "000001419222a0", p5, false},
		{"SI", "000001419622a0", p5, false},
		{"invalid slice type", "000001418b88a8", p5, false},
		{"P then B", p + "000001414a22a0", p5, false},
		{"P then I", p + "000001414e22a0", p5, false},
		{"missing first slice", mb1, p5, false},
		{"second picture", p + p5, p5, false},
		{"repeated macroblock", p + mb1 + mb1, p5, false},
		{"reversed slices", p + "00000141788a80" + mb1, p5, false},
		{"changed frame prefix", p + "00000141590a80", p5, false},
		{"changed reference status", p + "000001015895", p5, false},
		{"changed PPS within picture", p + "000001415422a0", p5, false},
		{"changed PPS across pair", "00000141d08a80", p5, false},
		{"PPS out of range", "00000141c020222a", "00000141c020222a", false},
		{"macroblock out of range", p + "00000141000020000e22a0", p5, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := hex.DecodeString(tc.a)
			if err != nil {
				t.Fatal(err)
			}
			b, err := hex.DecodeString(tc.b)
			if err != nil {
				t.Fatal(err)
			}
			if got := avcReadbackPair(a, b); got != tc.want {
				t.Errorf("avcReadbackPair(%x, %x) = %v, want %v", a, b, got, tc.want)
			}
			if !tc.want && avcReadbackPair(b, a) {
				t.Error("accepted invalid pair in reverse order")
			}
		})
	}
}

func TestAVCReadbackPairLimits(t *testing.T) {
	p := []byte{0, 0, 1, 0x41, 0xe2, 0x2a}
	next := []byte{0, 0, 1, 0x41, 0xe4, 0x2a}
	large := bytes.Repeat([]byte{0x55}, maxPendingBytes+1)
	copy(large, p)
	if !avcReadbackPair(large[:maxPendingBytes], next) || avcReadbackPair(large, next) {
		t.Fatal("wrong access unit byte limit")
	}

	slices := bytes.Clone(p)
	for i := range maxAVCNALs - 1 {
		// Same P slice with first_mb_in_slice = 4096 + 2*i.
		slices = append(slices, 0, 0, 1, 0x41, 0, 8, byte(i), 0xe2, 0x2a)
	}
	withAUD := append([]byte{0, 0, 1, 9, 0x30}, slices...)
	if !avcReadbackPair(slices, next) || avcReadbackPair(withAUD, next) {
		t.Fatal("wrong access unit NAL limit")
	}
}
