package mobilelive

import (
	"bytes"
	"encoding/binary"
	"testing"

	"opengv/internal/codec"
	"opengv/internal/proto"
)

// audioPacket frames one IMA ADPCM block exactly as the host publisher does:
// magic, sequence, payload length, then the fixed-size codec packet. Each call
// uses a fresh encoder, and the decoder reseeds itself from every packet.
func audioPacket(seq uint16, pcm []int16) []byte {
	packet := codec.NewEncoder().EncodePacket(pcm)
	if len(packet) != codec.PacketSize {
		panic("encoder produced a short audio packet")
	}
	pkt := make([]byte, 6+len(packet))
	binary.LittleEndian.PutUint16(pkt[0:], proto.AudioMagic)
	binary.LittleEndian.PutUint16(pkt[2:], seq)
	binary.LittleEndian.PutUint16(pkt[4:], uint16(len(packet)))
	copy(pkt[6:], packet)
	return pkt
}

func testPCM(seed int) []int16 {
	pcm := make([]int16, codec.BlockSamples*AudioChannels)
	for i := range pcm {
		pcm[i] = int16((seed*4099 + i*37) % 20000)
	}
	return pcm
}

// decodedBlock is the exact PCM the session must hand to AudioTrack for one
// packet, computed independently of the session's own decoder.
func decodedBlock(pkt []byte) []byte {
	scratch := make([]int16, codec.BlockSamples*AudioChannels)
	n := codec.NewDecoder().DecodePacket(pkt[6:], scratch)
	out := make([]byte, n*2)
	for i := 0; i < n; i++ {
		binary.LittleEndian.PutUint16(out[i*2:], uint16(scratch[i]))
	}
	return out
}

func TestAudioDecodesCountsAndQueues(t *testing.T) {
	s, _ := openScript(t, join(sps, pps))
	if !s.SetAudioEnabled(true) {
		t.Fatal("audio switch refused on a live session")
	}
	for i := 0; i < 3; i++ {
		s.acceptAudio(audioPacket(uint16(i), testPCM(i)))
	}
	a := s.Audio()
	if !a.Enabled || !a.Ready || a.Blocks != 3 || a.Queued != 3 || a.Dropped != 0 {
		t.Fatalf("audio status = %+v", a)
	}
	if a.Rate != int(proto.AudioRate) || a.Channels != int(proto.AudioChannels) {
		t.Fatalf("sink format %d Hz / %d ch does not match the wire", a.Rate, a.Channels)
	}
	block := s.NextAudio()
	if len(block) != codec.BlockSamples*AudioChannels*2 {
		t.Fatalf("block = %d bytes, want one 10 ms stereo block", len(block))
	}
	if !bytes.Equal(block, decodedBlock(audioPacket(0, testPCM(0)))) {
		t.Fatal("queued PCM does not match the packet that arrived")
	}
	if s.Audio().Queued != 2 {
		t.Fatal("playback did not consume exactly one block")
	}
	if s.NextAudio() == nil || s.NextAudio() == nil || s.NextAudio() != nil {
		t.Fatal("drained queue still reported blocks")
	}
}

// A header the transport would not have produced must never reach the decoder.
func TestAudioRejectsMalformedPacket(t *testing.T) {
	s, _ := openScript(t, join(sps, pps))
	s.SetAudioEnabled(true)
	good := audioPacket(1, testPCM(1))
	bad := []byte{0x4F, 0x41, 0x01, 0x00, 0x00, 0x00}
	s.acceptAudio(bad)
	s.acceptAudio(good[:len(good)-1])
	if a := s.Audio(); a.Blocks != 0 || a.Queued != 0 {
		t.Fatalf("malformed packet counted: %+v", a)
	}
	s.acceptAudio(good)
	if a := s.Audio(); a.Blocks != 1 {
		t.Fatalf("valid packet after rejects = %+v", a)
	}
}

func TestAudioMutedCountsWithoutPlaying(t *testing.T) {
	s, _ := openScript(t, join(sps, pps))
	s.SetAudioEnabled(true)
	if !s.SetAudioMuted(true) {
		t.Fatal("mute refused on a live session")
	}
	s.acceptAudio(audioPacket(1, testPCM(1)))
	a := s.Audio()
	if !a.Muted || a.Blocks != 1 || a.Queued != 0 || a.Dropped != 1 {
		t.Fatalf("muted status = %+v", a)
	}
	if s.NextAudio() != nil {
		t.Fatal("muted sink handed samples to the player")
	}
	if !s.SetAudioMuted(false) {
		t.Fatal("unmute refused")
	}
	s.acceptAudio(audioPacket(2, testPCM(2)))
	if a := s.Audio(); a.Muted || a.Queued != 1 || a.Dropped != 1 {
		t.Fatalf("unmuted status = %+v", a)
	}
}

func TestAudioQueueDropsOldestBlock(t *testing.T) {
	s, _ := openScript(t, join(sps, pps))
	s.SetAudioEnabled(true)
	total := audioQueueBlocks + 4
	packets := make([][]byte, total)
	for i := 0; i < total; i++ {
		packets[i] = audioPacket(uint16(i+1), testPCM(i))
		s.acceptAudio(packets[i])
	}
	a := s.Audio()
	if a.Queued != audioQueueBlocks || a.Dropped != 4 || a.Blocks != int64(total) {
		t.Fatalf("bounded queue status = %+v", a)
	}
	first := s.NextAudio()
	if !bytes.Equal(first, decodedBlock(packets[4])) {
		t.Fatal("queue kept its stale head instead of dropping the oldest block")
	}
	last := first
	for {
		next := s.NextAudio()
		if next == nil {
			break
		}
		last = next
	}
	if !bytes.Equal(last, decodedBlock(packets[total-1])) {
		t.Fatal("queue did not end on the newest block")
	}
}

func TestAudioRejectsDuplicateAndLateSequence(t *testing.T) {
	s, _ := openScript(t, join(sps, pps))
	s.SetAudioEnabled(true)
	s.acceptAudio(audioPacket(10, testPCM(10)))
	s.acceptAudio(audioPacket(10, testPCM(11))) // duplicate sequence
	s.acceptAudio(audioPacket(9, testPCM(12)))  // late block
	s.acceptAudio(audioPacket(11, testPCM(13)))
	if a := s.Audio(); a.Blocks != 2 || a.Queued != 2 {
		t.Fatalf("duplicate/late packet accepted: %+v", a)
	}
	if !bytes.Equal(s.NextAudio(), decodedBlock(audioPacket(10, testPCM(10)))) {
		t.Fatal("first accepted block was replaced by a duplicate")
	}
	if !bytes.Equal(s.NextAudio(), decodedBlock(audioPacket(11, testPCM(13)))) {
		t.Fatal("block after a late duplicate was lost")
	}
}

func TestAudioOffHoldsNoPlayback(t *testing.T) {
	s, _ := openScript(t, join(sps, pps))
	s.acceptAudio(audioPacket(1, testPCM(1)))
	a := s.Audio()
	if a.Enabled || !a.Ready || a.Queued != 0 || a.Blocks != 1 || a.Dropped != 1 {
		t.Fatalf("default-off status = %+v", a)
	}
	if s.NextAudio() != nil {
		t.Fatal("playback off still handed samples out")
	}
	if !s.SetAudioEnabled(true) {
		t.Fatal("audio switch refused")
	}
	s.acceptAudio(audioPacket(2, testPCM(2)))
	if s.NextAudio() == nil {
		t.Fatal("enabling playback did not resume the queue")
	}
}

func TestAudioSwitchAfterClose(t *testing.T) {
	s, _ := openScript(t, join(sps, pps))
	s.Close()
	if s.SetAudioEnabled(true) || s.SetAudioMuted(true) || s.NextAudio() != nil {
		t.Fatal("closed session accepted playback control")
	}
	if a := s.Audio(); a.Enabled || a.Muted || a.Blocks != 0 || a.Queued != 0 {
		t.Fatalf("closed session reported audio: %+v", a)
	}
}
