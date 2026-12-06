// Package speech is the speech chain of the Cheshire hub: an Ogg muxer for
// STT, a speaches client (OpenAI-compatible STT) and a qwen3-tts-ru client
// (streaming TTS through the tts-ru-prep proxy). The hub re-encodes
// nothing (docs/design.md §6): the station's Opus is packed into Ogg as
// is, synthesised PCM goes to the station as is, so there is only
// container packing and two network clients here, no codecs.
package speech

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// The OggS checksum polynomial and table (RFC 3533 §4.2): 0x04c11db7,
// init 0, no input/output reflection and no final XOR. The polynomial
// is the same as CRC-32/MPEG-2, but the init differs (0, not 0xFFFFFFFF), so
// hash/crc32 cannot be used in any mode and we build our own table.
// External checks are in the tests: a BOS page written by libogg
// (CRC 0x57b28463), and end-to-end decoding with ffmpeg.
const oggCRCPoly = 0x04c11db7

var oggCRCTable [256]uint32

func init() {
	for i := uint32(0); i < 256; i++ {
		r := i << 24
		for bit := 0; bit < 8; bit++ {
			if r&0x80000000 != 0 {
				r = r<<1 ^ oggCRCPoly
			} else {
				r <<= 1
			}
		}
		oggCRCTable[i] = r
	}
}

// oggCRC computes the checksum of a whole page; the CRC field inside page
// must be zeroed for the computation (writePage does that, then
// writes the sum in place, RFC 3533 §4.2).
func oggCRC(page []byte) uint32 {
	var crc uint32
	for _, b := range page {
		crc = crc<<8 ^ oggCRCTable[byte(crc>>24)^b]
	}
	return crc
}

const (
	oggCapture    = "OggS"
	oggHeaderSize = 27  // page header bytes before the segment table
	oggMaxSegment = 255 // maximum lacing values per page

	// oggMaxPacket is the largest packet that fits into one page without
	// splitting: it needs floor(L/255)+1 lacing values (a trailing one < 255
	// closes the packet), at most 255 of them, ⇒ L ≤ 254*255+254 = 65024.
	oggMaxPacket = 255*255 - 1

	oggBOS = 0x02 // beginning of stream flag
	oggEOS = 0x04 // end of stream flag
)

// errOggClosed means the muxer is already closed (after Close).
var errOggClosed = errors.New("speech/ogg: muxer closed")

// OggMuxer assembles an Ogg stream from the station's Opus packets. The hub receives
// 20 ms packets from the Connect stream and packs them into Ogg for speaches
// without re-encoding (design.md §5.1, §6.1). The muxer writes the Opus headers (OpusHead,
// OpusTags) itself; the granule position is the accumulated
// Opus time: the container always counts it at 48 kHz (960 per 20 ms frame),
// regardless of the station's capture rate, since it is a container field, not a
// codec one. Pages do not split a packet: Opus frames are small, the page
// limit is more than enough.
type OggMuxer struct {
	w       io.Writer
	serial  uint32   // random per stream (RFC 3533 §3.3)
	seq     uint32   // page number; the first two are headers
	granule uint64   // accumulated 48 kHz samples of the last written packet
	lacing  []byte   // pending lacing values of the current page
	packets [][]byte // packet bodies matching lacing
	closed  bool
}

// NewOggMuxer creates the stream and writes the two header pages at once:
// OpusHead (BOS) and OpusTags. inputSampleRate is the source signal's rate
// before encoding (16000 on the station): it goes into OpusHead for
// reference and does not affect the granule (always 48 kHz).
func NewOggMuxer(w io.Writer, inputSampleRate uint32) (*OggMuxer, error) {
	var serial [4]byte
	if _, err := rand.Read(serial[:]); err != nil {
		return nil, fmt.Errorf("speech/ogg: serial number: %w", err)
	}
	m := &OggMuxer{
		w:      w,
		serial: binary.LittleEndian.Uint32(serial[:]),
	}
	head := opusHead(inputSampleRate)
	if err := m.writePage(oggBOS, 0, lacingFor(head), [][]byte{head}); err != nil {
		return nil, err
	}
	tags := opusTags()
	if err := m.writePage(0, 0, lacingFor(tags), [][]byte{tags}); err != nil {
		return nil, err
	}
	return m, nil
}

// WriteOpusPacket adds the next packet. samples is how many samples of
// 48 kHz Opus time the packet holds (a 20 ms frame = 960): the muxer
// accumulates the granule position itself, the caller need not keep a counter.
func (m *OggMuxer) WriteOpusPacket(packet []byte, samples uint64) error {
	if m.closed {
		return errOggClosed
	}
	if len(packet) == 0 {
		return errors.New("speech/ogg: empty packet, Opus never has those")
	}
	if len(packet) > oggMaxPacket {
		return fmt.Errorf("speech/ogg: a %d-byte packet does not fit into a page without splitting (max %d)", len(packet), oggMaxPacket)
	}
	l := lacingFor(packet)
	// A page holds at most 255 lacing values; if the new packet does not
	// fit, what has accumulated goes out as a separate page without EOS.
	if len(m.lacing)+len(l) > oggMaxSegment {
		if err := m.Flush(); err != nil {
			return err
		}
	}
	m.lacing = append(m.lacing, l...)
	m.packets = append(m.packets, packet)
	// granule is the time at the end of the packet, so the samples are added right away.
	m.granule += samples
	return nil
}

// Flush pushes the accumulated packets out as a page without the EOS flag, so
// what is already written can be decoded on the fly (speaches reads the stream).
// An empty Flush is a no-op.
func (m *OggMuxer) Flush() error {
	if m.closed {
		return errOggClosed
	}
	if len(m.lacing) == 0 {
		return nil
	}
	if err := m.writePage(0, m.granule, m.lacing, m.packets); err != nil {
		return err
	}
	m.lacing = m.lacing[:0]
	m.packets = m.packets[:0]
	return nil
}

// Close writes the final page with the EOS flag (the decoder learns from it
// that the stream is over) and closes the stream. If anything is still pending
// at Close, it goes into that same page; otherwise an empty page carries EOS,
// which RFC 3533 allows. Close is idempotent (a second
// call is a no-op), so it can sit in a defer next to an explicit one.
func (m *OggMuxer) Close() error {
	if m.closed {
		return nil
	}
	m.closed = true
	lacing, packets := m.lacing, m.packets
	m.lacing, m.packets = nil, nil
	return m.writePage(oggEOS, m.granule, lacing, packets)
}

// writePage assembles and writes one page: the 27-byte header,
// the segment table, the packet bodies, and on top the CRC with the sum field zeroed.
func (m *OggMuxer) writePage(headerType byte, granule uint64, lacing []byte, packets [][]byte) error {
	page := make([]byte, oggHeaderSize+len(lacing))
	copy(page, oggCapture)
	page[4] = 0 // stream version
	page[5] = headerType
	binary.LittleEndian.PutUint64(page[6:], granule)
	binary.LittleEndian.PutUint32(page[14:], m.serial)
	binary.LittleEndian.PutUint32(page[18:], m.seq)
	page[26] = byte(len(lacing)) // number of values in the segment table
	copy(page[27:], lacing)
	for _, p := range packets {
		page = append(page, p...)
	}
	binary.LittleEndian.PutUint32(page[22:], oggCRC(page))
	if _, err := m.w.Write(page); err != nil {
		return fmt.Errorf("speech/ogg: page %d: %w", m.seq, err)
	}
	m.seq++
	return nil
}

// lacingFor builds the lacing values for one packet (RFC 3533 §3.2.1):
// 255 until the packet ends; a tail < 255 closes it. A packet whose length
// is a multiple of 255 gets a closing 0, otherwise the boundary cannot be found.
func lacingFor(p []byte) []byte {
	var l []byte
	n := len(p)
	for n >= 255 {
		l = append(l, 255)
		n -= 255
	}
	return append(l, byte(n))
}

// opusHead builds the OpusHead header packet. Pre-skip 0 is
// conservative: the hub does not re-encode and does not know the station encoder's
// exact value; the speaches decoder (ffmpeg) applies its own defaults.
func opusHead(inputSampleRate uint32) []byte {
	p := make([]byte, 19)
	copy(p, "OpusHead")
	p[8] = 1                                               // header version
	p[9] = 1                                               // channels: the station sends mono
	binary.LittleEndian.PutUint16(p[10:], 0)               // pre-skip
	binary.LittleEndian.PutUint32(p[12:], inputSampleRate) // source rate, for reference
	binary.LittleEndian.PutUint16(p[16:], 0)               // output gain
	p[18] = 0                                              // mapping family 0 (mono without a channel map)
	return p
}

// opusTags is a minimal OpusTags with the vendor name; no user
// comments.
func opusTags() []byte {
	const vendor = "cheshire"
	p := make([]byte, 0, 8+4+len(vendor)+4)
	p = append(p, "OpusTags"...)
	p = binary.LittleEndian.AppendUint32(p, uint32(len(vendor)))
	p = append(p, vendor...)
	return binary.LittleEndian.AppendUint32(p, 0)
}
