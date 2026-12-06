package speech

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"testing"
)

// oggTestPage is a parsed page for checks in tests.
type oggTestPage struct {
	headerType byte
	granule    uint64
	serial     uint32
	seq        uint32
	crc        uint32
	lacing     []byte
	body       []byte
}

// failWriter is a writer that always fails: the hub must return
// the error, not lose it.
type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("boom") }

// parseOggPages walks the stream's pages and checks their internal
// consistency: capture pattern, version 0, CRC self-check (the field
// is zeroed and recomputed with the same function), and that the lacing sum
// equals the body length.
func parseOggPages(t *testing.T, data []byte) []oggTestPage {
	t.Helper()
	var pages []oggTestPage
	off := 0
	for off < len(data) {
		rest := data[off:]
		if len(rest) < 27 || string(rest[:4]) != oggCapture {
			t.Fatalf("page #%d: no capture pattern %q at offset %d", len(pages), oggCapture, off)
		}
		if rest[4] != 0 {
			t.Fatalf("page #%d: version %d, want 0", len(pages), rest[4])
		}
		nSeg := int(rest[26])
		if len(rest) < 27+nSeg {
			t.Fatalf("page #%d: segment table cut short", len(pages))
		}
		bodyLen := 0
		for _, l := range rest[27 : 27+nSeg] {
			bodyLen += int(l)
		}
		total := 27 + nSeg + bodyLen
		if len(rest) < total {
			t.Fatalf("page #%d: body shorter than the lacing sum", len(pages))
		}
		p := oggTestPage{
			headerType: rest[5],
			granule:    binary.LittleEndian.Uint64(rest[6:14]),
			serial:     binary.LittleEndian.Uint32(rest[14:18]),
			seq:        binary.LittleEndian.Uint32(rest[18:22]),
			crc:        binary.LittleEndian.Uint32(rest[22:26]),
			lacing:     append([]byte(nil), rest[27:27+nSeg]...),
			body:       append([]byte(nil), rest[27+nSeg:total]...),
		}
		zeroed := append([]byte(nil), rest[:total]...)
		for i := 22; i < 26; i++ {
			zeroed[i] = 0
		}
		if got := oggCRC(zeroed); got != p.crc {
			t.Fatalf("page #%d: recomputed CRC %#08x != written %#08x", len(pages), got, p.crc)
		}
		if bodyLen != len(p.body) {
			t.Fatalf("page #%d: lacing sum %d != body length %d", len(pages), bodyLen, len(p.body))
		}
		pages = append(pages, p)
		off += total
	}
	return pages
}

// extractPackets assembles packets from pages by lacing values: a value
// < 255 closes a packet. Packets split across pages are not
// handled: the muxer cannot produce them by design.
func extractPackets(pages []oggTestPage) [][]byte {
	var packets [][]byte
	var cur []byte
	for _, p := range pages {
		pos := 0
		for _, l := range p.lacing {
			cur = append(cur, p.body[pos:pos+int(l)]...)
			pos += int(l)
			if l < 255 {
				packets = append(packets, cur)
				cur = nil
			}
		}
	}
	return packets
}

// TestOggCRCVector is an external check: the BOS page of a real Ogg
// written by ffmpeg/libopus (its CRC computed by libogg), plus a comparison
// of the table implementation with the bitwise one. The vector 0x0376e6e7 (CRC-32/MPEG-2)
// does NOT fit here: that variant has init 0xFFFFFFFF, while RFC 3533 sets
// init 0, so they are two different CRCs.
func TestOggCRCVector(t *testing.T) {
	// 47 bytes: OggS header (22-25 zero) + lacing 19 + OpusHead.
	// The vector has the CRC written in place of the field (0x57b28463, LE); for the computation
	// the field must be zero, which is what writePage does.
	page, err := hex.DecodeString(
		"4f67675300020000000000000000fb32a190000000006384b25701134f7075734865616401013801803e0000000000")
	if err != nil {
		t.Fatalf("vector: %v", err)
	}
	for i := 22; i < 26; i++ {
		page[i] = 0
	}
	if got := oggCRC(page); got != 0x57b28463 {
		t.Fatalf("oggCRC(libogg page) = %#08x, want 0x57b28463", got)
	}
	if got := oggCRC([]byte("123456789")); got != 0x89a1897f {
		t.Fatalf("oggCRC(123456789) = %#08x, want 0x89a1897f (init 0, no reflection)", got)
	}
	// A bitwise recomputation with the same definition must not differ
	// from the table on any input.
	for _, in := range [][]byte{nil, {0}, {0xff}, []byte("OggS\x00\x00"), bytes.Repeat([]byte{0x5a}, 700)} {
		var crc uint32
		for _, b := range in {
			crc ^= uint32(b) << 24
			for i := 0; i < 8; i++ {
				if crc&0x80000000 != 0 {
					crc = crc<<1 ^ oggCRCPoly
				} else {
					crc <<= 1
				}
			}
		}
		if crc != oggCRC(in) {
			t.Fatalf("table and bitwise CRC differ on %v: %#08x != %#08x", in, oggCRC(in), crc)
		}
	}
}

// TestOggMuxerRoundtrip: header pages, OpusHead and OpusTags content,
// granules, EOS and byte-for-byte equal packets after parsing.
func TestOggMuxerRoundtrip(t *testing.T) {
	var buf bytes.Buffer
	m, err := NewOggMuxer(&buf, 16000)
	if err != nil {
		t.Fatalf("NewOggMuxer: %v", err)
	}
	packets := [][]byte{
		bytes.Repeat([]byte{0x11}, 10),  // an ordinary frame
		bytes.Repeat([]byte{0x22}, 255), // exactly 255: lacing gets a closing 0
		bytes.Repeat([]byte{0x33}, 600), // several 255 values in lacing
	}
	for _, p := range packets {
		if err := m.WriteOpusPacket(p, 960); err != nil {
			t.Fatalf("WriteOpusPacket: %v", err)
		}
	}
	if err := m.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	pages := parseOggPages(t, buf.Bytes())
	// OpusHead, OpusTags, data and a final empty page with EOS.
	if len(pages) != 4 {
		t.Fatalf("%d pages, want 4", len(pages))
	}
	for i, p := range pages {
		if p.seq != uint32(i) {
			t.Errorf("page #%d: seq %d", i, p.seq)
		}
		if p.serial != pages[0].serial {
			t.Errorf("page #%d: serial %d != %d, must be one per stream", i, p.serial, pages[0].serial)
		}
	}
	if pages[0].headerType&oggBOS == 0 {
		t.Error("the first page must carry the BOS flag")
	}
	if pages[0].headerType&oggEOS != 0 {
		t.Error("the first page must not be EOS")
	}
	for _, p := range pages[1:] {
		if p.headerType&oggBOS != 0 {
			t.Error("BOS must be on the first page only")
		}
	}
	if pages[3].headerType&oggEOS == 0 {
		t.Error("the last page must carry the EOS flag")
	}

	// OpusHead: mono, pre-skip 0, reference rate 16000, gain 0,
	// mapping family 0.
	head := pages[0].body
	if len(head) != 19 || string(head[:8]) != "OpusHead" {
		t.Fatalf("OpusHead: %x", head)
	}
	if head[8] != 1 || head[9] != 1 {
		t.Errorf("OpusHead: version %d, channels %d; want 1 and 1 (mono)", head[8], head[9])
	}
	if binary.LittleEndian.Uint16(head[10:]) != 0 {
		t.Errorf("OpusHead: pre-skip %d, want 0", binary.LittleEndian.Uint16(head[10:]))
	}
	if binary.LittleEndian.Uint32(head[12:]) != 16000 {
		t.Errorf("OpusHead: input sample rate %d, want 16000", binary.LittleEndian.Uint32(head[12:]))
	}
	if binary.LittleEndian.Uint16(head[16:]) != 0 || head[18] != 0 {
		t.Error("OpusHead: gain and mapping family must be 0")
	}

	// OpusTags: vendor "cheshire", no comments.
	tags := pages[1].body
	if len(tags) != 8+4+len("cheshire")+4 || string(tags[:8]) != "OpusTags" {
		t.Fatalf("OpusTags: %x", tags)
	}
	if n := binary.LittleEndian.Uint32(tags[8:]); n != uint32(len("cheshire")) {
		t.Errorf("OpusTags: vendor length %d, want %d", n, len("cheshire"))
	}
	if string(tags[12:12+len("cheshire")]) != "cheshire" {
		t.Errorf("OpusTags: vendor %q, want %q", tags[12:12+len("cheshire")], "cheshire")
	}
	if binary.LittleEndian.Uint32(tags[12+len("cheshire"):]) != 0 {
		t.Error("OpusTags: the comment list must be empty")
	}

	// The data page's granule is the accumulated 48 kHz Opus time of all
	// packets in it: 3 frames of 960.
	if pages[2].granule != 960*3 {
		t.Errorf("data page granule %d, want %d", pages[2].granule, 960*3)
	}
	if pages[3].granule != 960*3 {
		t.Errorf("EOS page granule %d, want %d", pages[3].granule, 960*3)
	}

	// Packets from the stream must match the written ones byte for byte.
	got := extractPackets(pages[2:])
	if len(got) != len(packets) {
		t.Fatalf("%d packets after parsing, want %d", len(got), len(packets))
	}
	for i := range packets {
		if !bytes.Equal(got[i], packets[i]) {
			t.Errorf("packet %d changed when packed", i)
		}
	}
}

// TestOggMuxerPageSplits: pages split at the limit of 255 lacing values,
// each page's granule is the time of its last packet, EOS ends up on
// the last data page.
func TestOggMuxerPageSplits(t *testing.T) {
	const n = 300 // 300 lacing values → two data pages: 255 + 45
	var buf bytes.Buffer
	m, err := NewOggMuxer(&buf, 16000)
	if err != nil {
		t.Fatalf("NewOggMuxer: %v", err)
	}
	for i := 0; i < n; i++ {
		if err := m.WriteOpusPacket([]byte{byte(i), byte(i >> 8)}, 960); err != nil {
			t.Fatalf("WriteOpusPacket #%d: %v", i, err)
		}
	}
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	pages := parseOggPages(t, buf.Bytes())
	data := pages[2:]
	if len(data) != 2 {
		t.Fatalf("%d data pages, want 2", len(data))
	}
	if data[0].headerType&oggEOS != 0 {
		t.Error("an intermediate page must not be EOS")
	}
	if data[1].headerType&oggEOS == 0 {
		t.Error("the final data page must be EOS")
	}
	if data[0].granule != 960*255 {
		t.Errorf("first data page granule %d, want %d", data[0].granule, 960*255)
	}
	if data[1].granule != 960*n {
		t.Errorf("final page granule %d, want %d", data[1].granule, 960*n)
	}
	got := extractPackets(data)
	if len(got) != n {
		t.Fatalf("%d packets after parsing, want %d", len(got), n)
	}
	for i, p := range got {
		if len(p) != 2 || p[0] != byte(i) || p[1] != byte(i>>8) {
			t.Errorf("packet %d is damaged: %x", i, p)
		}
	}
}

// TestOggMuxerLifecycle: an empty Flush is a no-op, Close is idempotent for
// defer, writes after Close are refused, writer errors surface at once.
func TestOggMuxerLifecycle(t *testing.T) {
	var buf bytes.Buffer
	m, err := NewOggMuxer(&buf, 16000)
	if err != nil {
		t.Fatalf("NewOggMuxer: %v", err)
	}
	if err := m.Flush(); err != nil {
		t.Errorf("an empty Flush must be a no-op: %v", err)
	}
	if buf.Len() == 0 {
		t.Error("header pages must be written at once")
	}
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := m.Close(); err != nil {
		t.Errorf("a second Close must be a no-op: %v", err)
	}
	if err := m.WriteOpusPacket([]byte{1}, 960); err == nil {
		t.Error("WriteOpusPacket after Close must fail")
	}
	if err := m.Flush(); err == nil {
		t.Error("Flush after Close must fail")
	}

	if _, err := NewOggMuxer(failWriter{}, 16000); err == nil {
		t.Error("a writer error must surface from NewOggMuxer")
	}
}

// TestOggMuxerBadPackets: an empty and a too large packet are errors,
// not silent damage to the stream.
func TestOggMuxerBadPackets(t *testing.T) {
	var buf bytes.Buffer
	m, err := NewOggMuxer(&buf, 16000)
	if err != nil {
		t.Fatalf("NewOggMuxer: %v", err)
	}
	defer func() { _ = m.Close() }()
	if err := m.WriteOpusPacket(nil, 960); err == nil {
		t.Error("an empty packet must fail")
	}
	if err := m.WriteOpusPacket(make([]byte, oggMaxPacket+1), 960); err == nil {
		t.Error("a packet larger than a page must fail")
	}
}
