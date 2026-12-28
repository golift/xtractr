package xtractr_test

import (
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"testing"

	"github.com/nwaples/rardecode/v2"
	"github.com/stretchr/testify/require"
)

const (
	rar5BlockFile = 2
	rar5HasExtra  = 0x0001
	rar5HasData   = 0x0002
	rar5HostUnix  = 1
	rar5ExtraLink = 5
)

type rar5Member struct {
	name     string
	data     []byte
	linkType byte
	target   string
	mode     uint64
}

func writeRAR5(t *testing.T, members ...rar5Member) string {
	t.Helper()

	base, err := os.ReadFile(filepath.Join("test_data", "hardlink.rar"))
	require.NoError(t, err)

	main, end := rar5MainAndEnd(t, base)
	out := append([]byte("Rar!\x1a\x07\x01\x00"), main...)

	for _, member := range members {
		out = append(out, rar5FileBlock(member)...)
	}

	out = append(out, end...)

	path := filepath.Join(t.TempDir(), "built.rar")
	require.NoError(t, os.WriteFile(path, out, 0o600)) //nolint:gosec // fixed name in a temp dir.

	return path
}

func rar5MainAndEnd(t *testing.T, data []byte) ([]byte, []byte) {
	t.Helper()

	var main, end []byte

	for off := 8; off < len(data); {
		size, sizeLen := rar5Uvarint(t, data[off+4:])
		headerEnd := off + 4 + sizeLen + int(size)
		body := data[off+4+sizeLen : headerEnd]
		typ, typeLen := rar5Uvarint(t, body)
		flags, flagLen := rar5Uvarint(t, body[typeLen:])
		rest := body[typeLen+flagLen:]

		var packed uint64
		if flags&rar5HasData != 0 {
			packed = rar5HeaderDataSize(t, flags, rest)
		}

		block := data[off : headerEnd+int(packed)]

		switch typ {
		case 1:
			main = append([]byte{}, block...)
		case 5:
			end = append([]byte{}, block...)
		}

		off = headerEnd + int(packed)
	}

	require.NotEmpty(t, main)
	require.NotEmpty(t, end)

	return main, end
}

func rar5FileBlock(member rar5Member) []byte {
	mode := member.mode
	if mode == 0 {
		mode = 0o644
	}

	header := appendRAR5Vint(nil, 0) // file flags
	header = appendRAR5Vint(header, uint64(len(member.data)))
	header = appendRAR5Vint(header, mode)
	header = appendRAR5Vint(header, 0) // stored
	header = appendRAR5Vint(header, rar5HostUnix)
	header = appendRAR5Vint(header, uint64(len(member.name)))
	header = append(header, member.name...)

	extra := []byte{}

	if member.linkType != rardecode.LinkTypeNone {
		record := appendRAR5Vint(nil, rar5ExtraLink)
		record = appendRAR5Vint(record, uint64(member.linkType))
		record = appendRAR5Vint(record, 0)
		record = appendRAR5Vint(record, uint64(len(member.target)))
		record = append(record, member.target...)
		extra = appendRAR5Vint(nil, uint64(len(record)))
		extra = append(extra, record...)
	}

	blockFlags := uint64(0)
	if len(extra) > 0 {
		blockFlags |= rar5HasExtra
	}

	if len(member.data) > 0 {
		blockFlags |= rar5HasData
	}

	body := appendRAR5Vint(nil, rar5BlockFile)
	body = appendRAR5Vint(body, blockFlags)

	if len(extra) > 0 {
		body = appendRAR5Vint(body, uint64(len(extra)))
	}

	if len(member.data) > 0 {
		body = appendRAR5Vint(body, uint64(len(member.data)))
	}

	body = append(body, header...)
	body = append(body, extra...)

	block := appendRAR5Vint(nil, uint64(len(body)))
	block = append(block, body...)

	sum := crc32.ChecksumIEEE(block)
	out := make([]byte, 4, 4+len(block)+len(member.data))
	binary.LittleEndian.PutUint32(out, sum)
	out = append(out, block...)
	out = append(out, member.data...)

	return out
}

func appendRAR5Vint(dst []byte, value uint64) []byte {
	for value >= 0x80 {
		dst = append(dst, byte(value)|0x80)
		value >>= 7
	}

	return append(dst, byte(value))
}
