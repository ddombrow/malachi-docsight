package convert

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"strings"
	"time"
	"unicode/utf16"
)

// Audio and video come out as what they say about themselves: tags (title,
// artist, album…), duration and format. Transcribing speech, which
// markitdown does through a cloud service, is outside a local converter.

// mediaMeta is what a media file's container and tags say.
type mediaMeta struct {
	kind                                          string // "Audio" or "Video"
	format                                        string
	title, artist, album, genre, track, date, cmt string
	duration                                      time.Duration
	channels, sampleRate, bits                    int
	width, height                                 int
	bitrate                                       int // kbit/s
}

func convertMedia(_ context.Context, in Input) (Result, error) {
	b, err := readAll(in)
	if err != nil {
		return Result{}, err
	}
	m := mediaMeta{kind: "Audio"}
	switch {
	case len(b) > 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WAVE":
		m.format = "WAV"
		wavMeta(b, &m)
	case bytes.HasPrefix(b, []byte("fLaC")):
		m.format = "FLAC"
		flacMeta(b, &m)
	case len(b) > 12 && string(b[4:8]) == "ftyp":
		m.format = "MP4 (" + strings.TrimSpace(string(b[8:12])) + ")"
		mp4Meta(b, &m)
	case bytes.HasPrefix(b, []byte("ID3")) || len(b) > 2 && b[0] == 0xFF && b[1]&0xE0 == 0xE0:
		m.format = "MP3"
		mp3Meta(b, &m)
	default:
		return Result{}, fmt.Errorf("%w: unrecognized audio or video container", ErrUnsupported)
	}
	var lines []string
	add := func(label, v string) {
		if v = strings.TrimSpace(strings.TrimRight(v, "\x00")); v != "" {
			lines = append(lines, fmt.Sprintf("**%s:** %s", label, v))
		}
	}
	add("Title", m.title)
	add("Artist", m.artist)
	add("Album", m.album)
	add("Track", m.track)
	add("Genre", m.genre)
	add("Date", m.date)
	add("Comment", m.cmt)
	add("Format", m.format)
	if m.duration > 0 {
		add("Duration", formatDuration(m.duration))
	}
	if m.width > 0 && m.height > 0 {
		add("Size", fmt.Sprintf("%d × %d pixels", m.width, m.height))
	}
	if m.channels > 0 {
		add("Channels", fmt.Sprint(m.channels))
	}
	if m.sampleRate > 0 {
		add("Sample rate", fmt.Sprintf("%d Hz", m.sampleRate))
	}
	if m.bits > 0 {
		add("Bits per sample", fmt.Sprint(m.bits))
	}
	if m.bitrate > 0 {
		add("Bit rate", fmt.Sprintf("%d kbit/s", m.bitrate))
	}
	return Result{Markdown: "# " + m.kind + "\n\n" + strings.Join(lines, "\n"), Title: m.title}, nil
}

func formatDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%.1f s", d.Seconds())
	}
	s := int(d.Round(time.Second).Seconds())
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// wavMeta reads a WAV file's format chunk, data length and INFO tags.
func wavMeta(b []byte, m *mediaMeta) {
	byteRate := 0
	for p := 12; p+8 <= len(b); {
		id, n := string(b[p:p+4]), int(binary.LittleEndian.Uint32(b[p+4:]))
		if n < 0 {
			return
		}
		body := b[p+8 : min(p+8+n, len(b))]
		switch id {
		case "fmt ":
			if len(body) >= 16 {
				m.channels = int(binary.LittleEndian.Uint16(body[2:]))
				m.sampleRate = int(binary.LittleEndian.Uint32(body[4:]))
				byteRate = int(binary.LittleEndian.Uint32(body[8:]))
				m.bits = int(binary.LittleEndian.Uint16(body[14:]))
			}
		case "data":
			if byteRate > 0 {
				m.duration = time.Duration(float64(n) / float64(byteRate) * float64(time.Second))
			}
		case "LIST":
			if len(body) >= 4 && string(body[:4]) == "INFO" {
				for q := 4; q+8 <= len(body); {
					k, l := string(body[q:q+4]), int(binary.LittleEndian.Uint32(body[q+4:]))
					if l < 0 || q+8+l > len(body) {
						break
					}
					v := string(decodeText(bytes.TrimRight(body[q+8:q+8+l], "\x00"), ""))
					switch k {
					case "INAM":
						m.title = v
					case "IART":
						m.artist = v
					case "IPRD":
						m.album = v
					case "IGNR":
						m.genre = v
					case "ICRD":
						m.date = v
					case "ICMT":
						m.cmt = v
					case "ITRK", "IPRT":
						m.track = v
					}
					q += 8 + l + l%2
				}
			}
		}
		p += 8 + n + n%2
	}
}

// flacMeta reads FLAC's STREAMINFO and Vorbis comment blocks.
func flacMeta(b []byte, m *mediaMeta) {
	for p := 4; p+4 <= len(b); {
		hdr := b[p]
		n := int(b[p+1])<<16 | int(b[p+2])<<8 | int(b[p+3])
		body := b[p+4 : min(p+4+n, len(b))]
		switch hdr & 0x7F {
		case 0: // STREAMINFO
			if len(body) >= 18 {
				v := binary.BigEndian.Uint64(body[10:])
				m.sampleRate = int(v >> 44)
				m.channels = int(v>>41&7) + 1
				m.bits = int(v>>36&31) + 1
				if samples := v & (1<<36 - 1); m.sampleRate > 0 {
					m.duration = time.Duration(float64(samples) / float64(m.sampleRate) * float64(time.Second))
				}
			}
		case 4: // VORBIS_COMMENT
			vorbisComments(body, m)
		}
		if hdr&0x80 != 0 { // the last block
			return
		}
		p += 4 + n
	}
}

func vorbisComments(b []byte, m *mediaMeta) {
	if len(b) < 8 {
		return
	}
	p := 4 + int(binary.LittleEndian.Uint32(b))
	if p+4 > len(b) {
		return
	}
	n := int(binary.LittleEndian.Uint32(b[p:]))
	p += 4
	for i := 0; i < n && p+4 <= len(b); i++ {
		l := int(binary.LittleEndian.Uint32(b[p:]))
		if l < 0 || p+4+l > len(b) {
			return
		}
		k, v, _ := strings.Cut(string(b[p+4:p+4+l]), "=")
		switch strings.ToUpper(k) {
		case "TITLE":
			m.title = v
		case "ARTIST":
			m.artist = v
		case "ALBUM":
			m.album = v
		case "GENRE":
			m.genre = v
		case "DATE":
			m.date = v
		case "TRACKNUMBER":
			m.track = v
		case "COMMENT", "DESCRIPTION":
			m.cmt = v
		}
		p += 4 + l
	}
}

// mp3Meta reads ID3v2 tags (2.2 to 2.4), else ID3v1, and the duration
// from the first frame: exact with a Xing/Info header, else estimated from
// a constant bit rate.
func mp3Meta(b []byte, m *mediaMeta) {
	audio := 0
	if bytes.HasPrefix(b, []byte("ID3")) && len(b) >= 10 {
		ver := b[3]
		size := syncsafe(b[6:10])
		audio = 10 + size
		tags := b[10:min(audio, len(b))]
		idLen, hdrLen := 4, 10
		if ver == 2 {
			idLen, hdrLen = 3, 6
		}
		for p := 0; p+hdrLen <= len(tags) && tags[p] != 0; {
			id := string(tags[p : p+idLen])
			var n int
			switch ver {
			case 2:
				n = int(tags[p+3])<<16 | int(tags[p+4])<<8 | int(tags[p+5])
			case 4:
				n = syncsafe(tags[p+4 : p+8])
			default:
				n = int(binary.BigEndian.Uint32(tags[p+4:]))
			}
			if n <= 0 || p+hdrLen+n > len(tags) {
				break
			}
			body := tags[p+hdrLen : p+hdrLen+n]
			switch id {
			case "TIT2", "TT2":
				m.title = id3Text(body)
			case "TPE1", "TP1":
				m.artist = id3Text(body)
			case "TALB", "TAL":
				m.album = id3Text(body)
			case "TCON", "TCO":
				m.genre = id3Text(body)
			case "TRCK", "TRK":
				m.track = id3Text(body)
			case "TDRC", "TYER", "TYE":
				m.date = id3Text(body)
			case "COMM", "COM":
				// encoding, language, a description, then the text
				if len(body) > 4 {
					parts := splitID3(body[0], body[4:])
					if len(parts) == 2 {
						m.cmt = parts[1]
					}
				}
			}
			p += hdrLen + n
		}
	} else if len(b) >= 128 && string(b[len(b)-128:len(b)-125]) == "TAG" {
		t := b[len(b)-128:]
		field := func(f []byte) string { return strings.TrimSpace(string(decodeText(bytes.TrimRight(f, "\x00"), ""))) }
		m.title, m.artist, m.album, m.date = field(t[3:33]), field(t[33:63]), field(t[63:93]), field(t[93:97])
	}
	mpegFrame(b, audio, m)
}

func syncsafe(b []byte) int {
	return int(b[0]&0x7F)<<21 | int(b[1]&0x7F)<<14 | int(b[2]&0x7F)<<7 | int(b[3]&0x7F)
}

// id3Text decodes a text frame: an encoding byte, then text.
func id3Text(b []byte) string {
	if len(b) < 1 {
		return ""
	}
	parts := splitID3(b[0], b[1:])
	return strings.Join(parts, "; ")
}

// splitID3 decodes NUL-separated strings in an ID3 encoding: 0 Latin-1,
// 1 UTF-16 with BOM, 2 UTF-16BE, 3 UTF-8.
func splitID3(enc byte, b []byte) []string {
	var out []string
	if enc == 1 || enc == 2 {
		for len(b) >= 2 {
			end := len(b) &^ 1
			for i := 0; i+1 < len(b); i += 2 {
				if b[i] == 0 && b[i+1] == 0 {
					end = i
					break
				}
			}
			s := b[:end]
			big := enc == 2
			if len(s) >= 2 && s[0] == 0xFE && s[1] == 0xFF {
				big, s = true, s[2:]
			} else if len(s) >= 2 && s[0] == 0xFF && s[1] == 0xFE {
				big, s = false, s[2:]
			}
			u := make([]uint16, len(s)/2)
			for i := range u {
				if big {
					u[i] = binary.BigEndian.Uint16(s[2*i:])
				} else {
					u[i] = binary.LittleEndian.Uint16(s[2*i:])
				}
			}
			out = append(out, string(utf16.Decode(u)))
			b = b[min(end+2, len(b)):]
		}
		return out
	}
	for _, p := range bytes.Split(bytes.TrimRight(b, "\x00"), []byte{0}) {
		if enc == 3 {
			out = append(out, string(p))
		} else {
			out = append(out, string(decodeText(p, "text/plain; charset=iso-8859-1")))
		}
	}
	return out
}

// mpegFrame reads the first MPEG audio frame header after the tags.
func mpegFrame(b []byte, start int, m *mediaMeta) {
	for p := start; p+4 <= len(b) && p < start+64<<10; p++ {
		h := binary.BigEndian.Uint32(b[p:])
		if h>>21 != 0x7FF {
			continue
		}
		version := h >> 19 & 3 // 3: MPEG-1, 2: MPEG-2, 0: MPEG-2.5
		layer := h >> 17 & 3   // 1: layer III
		bi := h >> 12 & 15
		si := h >> 10 & 3
		if version == 1 || layer != 1 || bi == 0 || bi == 15 || si == 3 {
			continue
		}
		rates := map[uint32][3]int{3: {44100, 48000, 32000}, 2: {22050, 24000, 16000}, 0: {11025, 12000, 8000}}
		v1 := []int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320}
		v2 := []int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160}
		m.sampleRate = rates[version][si]
		m.channels = 2
		if h>>6&3 == 3 {
			m.channels = 1
		}
		perFrame := 1152
		m.bitrate = v1[bi]
		if version != 3 {
			perFrame, m.bitrate = 576, v2[bi]
		}
		// A Xing or Info header in the first frame counts the frames.
		for _, tag := range []string{"Xing", "Info"} {
			if i := bytes.Index(b[p:min(p+200, len(b))], []byte(tag)); i >= 0 && p+i+12 <= len(b) {
				flags := binary.BigEndian.Uint32(b[p+i+4:])
				if flags&1 != 0 {
					frames := binary.BigEndian.Uint32(b[p+i+8:])
					m.duration = time.Duration(float64(frames) * float64(perFrame) / float64(m.sampleRate) * float64(time.Second))
					m.bitrate = 0 // variable
					return
				}
			}
		}
		if m.bitrate > 0 {
			m.duration = time.Duration(float64(len(b)-p) * 8 / float64(m.bitrate*1000) * float64(time.Second))
		}
		return
	}
}

// mp4Meta walks an MP4/QuickTime atom tree: duration from mvhd, video size
// from tkhd, audio format from the sample description, and iTunes-style
// tags from ilst.
func mp4Meta(b []byte, m *mediaMeta) {
	var walk func(b []byte, depth int)
	walk = func(b []byte, depth int) {
		for p := 0; p+8 <= len(b) && depth < 12; {
			n := int(binary.BigEndian.Uint32(b[p:]))
			typ := string(b[p+4 : p+8])
			hdr := 8
			if n == 1 && p+16 <= len(b) {
				n, hdr = int(binary.BigEndian.Uint64(b[p+8:])), 16
			} else if n == 0 {
				n = len(b) - p
			}
			if n < hdr || p+n > len(b) || n < 0 {
				return
			}
			body := b[p+hdr : p+n]
			switch typ {
			case "moov", "trak", "mdia", "minf", "stbl", "udta", "ilst":
				walk(body, depth+1)
			case "meta":
				if len(body) > 4 {
					walk(body[4:], depth+1) // version and flags first
				}
			case "mvhd":
				var scale, dur float64
				if len(body) >= 32 && body[0] == 1 {
					scale, dur = float64(binary.BigEndian.Uint32(body[20:])), float64(binary.BigEndian.Uint64(body[24:]))
				} else if len(body) >= 20 {
					scale, dur = float64(binary.BigEndian.Uint32(body[12:])), float64(binary.BigEndian.Uint32(body[16:]))
				}
				if scale > 0 {
					m.duration = time.Duration(dur / scale * float64(time.Second))
				}
			case "tkhd":
				if len(body) >= 84 {
					w, h := binary.BigEndian.Uint32(body[len(body)-8:])>>16, binary.BigEndian.Uint32(body[len(body)-4:])>>16
					if w > 0 && h > 0 {
						m.width, m.height, m.kind = int(w), int(h), "Video"
					}
				}
			case "stsd":
				// version/flags, count, then the first sample entry
				if len(body) >= 16 {
					entry := body[8:]
					if len(entry) >= 36 && isAudioCodec(string(entry[4:8])) {
						m.channels = int(binary.BigEndian.Uint16(entry[24:]))
						m.bits = int(binary.BigEndian.Uint16(entry[26:]))
						m.sampleRate = int(binary.BigEndian.Uint32(entry[32:]) >> 16)
					}
				}
			case "\xa9nam", "\xa9ART", "\xa9alb", "\xa9gen", "\xa9day", "\xa9cmt", "trkn", "desc":
				v := ilstValue(body)
				switch typ {
				case "\xa9nam":
					m.title = v
				case "\xa9ART":
					m.artist = v
				case "\xa9alb":
					m.album = v
				case "\xa9gen":
					m.genre = v
				case "\xa9day":
					m.date = v
				case "\xa9cmt", "desc":
					if m.cmt == "" {
						m.cmt = v
					}
				case "trkn":
					m.track = v
				}
			}
			p += n
		}
	}
	walk(b, 0)
}

func isAudioCodec(fourcc string) bool {
	switch fourcc {
	case "mp4a", "alac", "ac-3", "ec-3", "Opus", "fLaC", ".mp3", "lpcm", "sowt", "twos":
		return true
	}
	return false
}

// ilstValue reads an ilst item's data atom: text, or a track number.
func ilstValue(item []byte) string {
	if len(item) < 16 || string(item[4:8]) != "data" {
		return ""
	}
	n := int(binary.BigEndian.Uint32(item))
	if n > len(item) || n < 16 {
		return ""
	}
	typ := binary.BigEndian.Uint32(item[8:]) & 0xFFFFFF
	val := item[16:n]
	if typ == 0 && len(val) >= 6 { // trkn: reserved, track, total
		track, total := binary.BigEndian.Uint16(val[2:]), binary.BigEndian.Uint16(val[4:])
		if total > 0 {
			return fmt.Sprintf("%d/%d", track, total)
		}
		return fmt.Sprint(track)
	}
	return string(val)
}
