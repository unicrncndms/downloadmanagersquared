package netif

import (
	"encoding/binary"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func stunSeed(attr []byte) []byte {
	b := make([]byte, 20, 20+len(attr))
	binary.BigEndian.PutUint16(b, stunBindSuccess)
	binary.BigEndian.PutUint16(b[2:], uint16(len(attr)))
	binary.BigEndian.PutUint32(b[4:], stunMagic)
	return append(b, attr...)
}

// FuzzParseStunResponse: any bytes from the network give an address or an error,
// quickly, and never panic. Run: go test -run=^$ -fuzz=FuzzParseStunResponse
func FuzzParseStunResponse(f *testing.F) {
	f.Add(stunSeed([]byte{0, 0x20, 0, 8, 0, 1, 0x21, 0x12, 0xe1, 0x12, 0xa6, 0x43}))
	f.Add(stunSeed([]byte{0, 1, 0, 8, 0, 1, 0, 80, 1, 2, 3, 4}))
	f.Add(stunSeed([]byte{0, 0x20, 0, 20, 0, 2, 0x21, 0x12, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}))
	f.Add(stunSeed([]byte{0, 1, 0, 1, 7}))             // an attribute of length 1: padded past the end
	f.Add(stunSeed([]byte{0, 1, 0, 5, 0, 0, 0, 0, 0})) // padding past the end
	f.Add(stunSeed([]byte{0, 1, 0xff, 0xff}))
	f.Add([]byte(nil))
	f.Fuzz(func(t *testing.T, b []byte) {
		start := time.Now()
		parseStunResponse(b, [12]byte{})
		if took := time.Since(start); took > time.Second {
			t.Fatalf("took %v", took)
		}
	})
}

// FuzzDNSMessage: the x/net DNS message parser, walked section by section as
// the engine's DNS code and its tests do, on any bytes: no panic, quick.
func FuzzDNSMessage(f *testing.F) {
	m := dnsmessage.Message{
		Header:    dnsmessage.Header{Response: true},
		Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName("a.example."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}},
		Answers: []dnsmessage.Resource{{
			Header: dnsmessage.ResourceHeader{Name: dnsmessage.MustNewName("a.example."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET},
			Body:   &dnsmessage.AResource{A: [4]byte{1, 2, 3, 4}},
		}},
	}
	if b, err := m.Pack(); err == nil {
		f.Add(b)
		f.Add(b[:len(b)/2])
	}
	f.Add([]byte{0, 0, 0x80, 0, 0, 1, 0, 1, 0, 0, 0, 0, 0xc0, 0x0c, 0, 1, 0, 1}) // a name pointing at itself
	f.Add([]byte(nil))
	f.Fuzz(func(t *testing.T, b []byte) {
		start := time.Now()
		var p dnsmessage.Parser
		if _, err := p.Start(b); err == nil {
			p.AllQuestions()
			p.AllAnswers()
			p.AllAuthorities()
			p.AllAdditionals()
		}
		var m dnsmessage.Message
		m.Unpack(b)
		if took := time.Since(start); took > time.Second {
			t.Fatalf("took %v", took)
		}
	})
}
