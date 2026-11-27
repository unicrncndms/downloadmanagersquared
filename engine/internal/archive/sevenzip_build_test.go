package archive

import (
	"encoding/binary"
	"hash/crc32"
	"unicode/utf16"
)

// szFile is one file of a 7z written by hand with sevenZipBytes, for what 7-Zip
// itself won't write.
type szFile struct {
	name  string
	data  []byte // its packed bytes (the Copy coder: the same as its content)
	usize uint64 // what the header says it unpacks to; 0 is len(data)
	crc   uint32 // 0 is "none" to DMS², but the digest is still written
	empty bool   // no stream: an empty file, or a folder when dir
	dir   bool
	anti  bool
	attr  uint32 // 0 for none
}

func szNumber(v uint64) []byte {
	if v < 0x80 {
		return []byte{byte(v)}
	}
	for i := 1; i < 8; i++ {
		if v < 1<<(7*uint(i+1)) {
			b := []byte{byte(0xff<<(8-uint(i))) | byte(v>>(8*uint(i)))}
			for j := 0; j < i; j++ {
				b = append(b, byte(v>>(8*uint(j))))
			}
			return b
		}
	}
	return binary.LittleEndian.AppendUint64([]byte{0xff}, v)
}

func szBits(bits []bool) []byte {
	b := make([]byte, (len(bits)+7)/8)
	for i, v := range bits {
		if v {
			b[i/8] |= 0x80 >> (i % 8)
		}
	}
	return b
}

// sevenZipBytes writes a 7z with one folder (the Copy coder) holding every file
// that has a stream, and a plain header. Sizes and names are as given.
func sevenZipBytes(files ...szFile) []byte {
	var packed []byte
	var streams []szFile
	for _, f := range files {
		if !f.empty {
			packed = append(packed, f.data...)
			streams = append(streams, f)
		}
	}
	var h []byte
	h = append(h, 0x01) // Header
	if len(streams) > 0 {
		h = append(h, 0x04)                             // MainStreamsInfo
		h = append(h, 0x06)                             // PackInfo
		h = append(h, szNumber(0)...)                   // pack position
		h = append(h, szNumber(1)...)                   // one pack stream
		h = append(h, 0x09)                             // sizes
		h = append(h, szNumber(uint64(len(packed)))...) //
		h = append(h, 0x00)                             // end PackInfo
		h = append(h, 0x07, 0x0b)                       // UnpackInfo, Folder
		h = append(h, szNumber(1)...)                   // one folder
		h = append(h, 0x00)                             // not external
		h = append(h, szNumber(1)...)                   // one coder
		h = append(h, 0x01, 0x00)                       // id size 1, simple; id 0 = Copy
		h = append(h, 0x0c)                             // CodersUnpackSize
		var total uint64
		for _, s := range streams {
			total += s.size()
		}
		h = append(h, szNumber(total)...)
		h = append(h, 0x00)       // end UnpackInfo
		h = append(h, 0x08, 0x0d) // SubStreamsInfo, NumUnpackStream
		h = append(h, szNumber(uint64(len(streams)))...)
		if len(streams) > 1 {
			h = append(h, 0x09)
			for _, s := range streams[:len(streams)-1] {
				h = append(h, szNumber(s.size())...)
			}
		}
		h = append(h, 0x0a, 0x01) // digests, all defined
		for _, s := range streams {
			h = binary.LittleEndian.AppendUint32(h, s.crc)
		}
		h = append(h, 0x00, 0x00) // end SubStreamsInfo, end StreamsInfo
	}
	h = append(h, 0x05) // FilesInfo
	h = append(h, szNumber(uint64(len(files)))...)
	var names []byte
	names = append(names, 0x00) // not external
	var empty, emptyFile, anti []bool
	var attrs []byte
	anyAttr, anyAnti, anyEmpty := false, false, false
	for _, f := range files {
		for _, u := range utf16.Encode([]rune(f.name)) {
			names = binary.LittleEndian.AppendUint16(names, u)
		}
		names = append(names, 0, 0)
		empty = append(empty, f.empty)
		if f.empty {
			anyEmpty = true
			emptyFile = append(emptyFile, !f.dir)
			anti = append(anti, f.anti)
			anyAnti = anyAnti || f.anti
		}
		attr := f.attr
		if f.dir && attr == 0 {
			attr = 0x10 // MS-DOS directory: it is what the library reads a folder from
		}
		anyAttr = anyAttr || attr != 0
		attrs = binary.LittleEndian.AppendUint32(attrs, attr)
	}
	prop := func(id byte, body []byte) {
		h = append(h, id)
		h = append(h, szNumber(uint64(len(body)))...)
		h = append(h, body...)
	}
	prop(0x11, names)
	if anyEmpty {
		prop(0x0e, szBits(empty))
		prop(0x0f, szBits(emptyFile))
		if anyAnti {
			prop(0x10, szBits(anti))
		}
	}
	if anyAttr {
		prop(0x15, append([]byte{0x01, 0x00}, attrs...))
	}
	h = append(h, 0x00, 0x00) // end FilesInfo, end Header

	start := binary.LittleEndian.AppendUint64(nil, uint64(len(packed)))
	start = binary.LittleEndian.AppendUint64(start, uint64(len(h)))
	start = binary.LittleEndian.AppendUint32(start, crc32.ChecksumIEEE(h))
	out := append([]byte{'7', 'z', 0xbc, 0xaf, 0x27, 0x1c, 0, 4}, binary.LittleEndian.AppendUint32(nil, crc32.ChecksumIEEE(start))...)
	out = append(out, start...)
	out = append(out, packed...)
	return append(out, h...)
}

func (f szFile) size() uint64 {
	if f.usize != 0 {
		return f.usize
	}
	return uint64(len(f.data))
}
