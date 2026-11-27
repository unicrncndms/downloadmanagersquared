package archive

import (
	"encoding/binary"
	"hash/crc32"
)

// rarFile is one file of a RAR5 written by hand with rar5Bytes (stored, not
// compressed), for what WinRAR itself won't write.
type rarFile struct {
	name     string
	data     []byte
	usize    uint64 // 0 is len(data)
	dir      bool
	unknown  bool   // the unpacked size is unknown (flag 0x08)
	badCRC   bool   // a CRC32 that is wrong
	method   uint64 // 0 is stored; others need a decoder, and only the headers are read
	dictBits uint64 // the dictionary field of the compression info
	redirect uint64 // a link or file-copy record in the extra area: its type (1 to 5); 0 for none
	target   string // that record's target
}

func rarV(v uint64) []byte {
	var b []byte
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

// rarBlock is a header: its CRC32, then its size and body.
func rarBlock(body []byte) []byte {
	h := append(rarV(uint64(len(body))), body...)
	return append(binary.LittleEndian.AppendUint32(nil, crc32.ChecksumIEEE(h)), h...)
}

func rar5Bytes(files ...rarFile) []byte {
	out := []byte("Rar!\x1a\x07\x01\x00")
	out = append(out, rarBlock([]byte{1, 0, 0})...) // main header: type 1, no flags, no archive flags
	for _, f := range files {
		var extra []byte
		if f.redirect != 0 {
			rec := append(rarV(f.redirect), 0)
			rec = append(rec, rarV(uint64(len(f.target)))...)
			rec = append(rec, f.target...)
			extra = append(rarV(uint64(len(rec)+1)), 5) // size covers type and body
			extra = append(extra, rec...)
		}
		usize := f.usize
		if usize == 0 {
			usize = uint64(len(f.data))
		}
		hflags := uint64(0x02) // data area
		if len(extra) > 0 {
			hflags |= 0x01
		}
		fflags := uint64(0x04) // CRC32
		if f.dir {
			fflags |= 0x01
		}
		if f.unknown {
			fflags |= 0x08
		}
		b := append(rarV(2), rarV(hflags)...)
		if len(extra) > 0 {
			b = append(b, rarV(uint64(len(extra)))...)
		}
		b = append(b, rarV(uint64(len(f.data)))...)
		b = append(b, rarV(fflags)...)
		b = append(b, rarV(usize)...)
		b = append(b, rarV(0)...) // attributes
		sum := crc32.ChecksumIEEE(f.data)
		if f.badCRC {
			sum ^= 0xffffffff
		}
		b = binary.LittleEndian.AppendUint32(b, sum)
		b = append(b, rarV(f.method<<7|f.dictBits<<10)...)
		b = append(b, rarV(1)...) // host OS: Unix
		b = append(b, rarV(uint64(len(f.name)))...)
		b = append(b, f.name...)
		b = append(b, extra...)
		out = append(out, rarBlock(b)...)
		out = append(out, f.data...)
	}
	return append(out, rarBlock([]byte{5, 0, 0})...) // end of archive
}
