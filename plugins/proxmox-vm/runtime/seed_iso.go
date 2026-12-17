package proxmoxvm

import (
	"encoding/binary"
	"errors"
	"sort"
	"strings"
)

// An ISO 9660 image with a few small files in its root directory, enough for a cloud-init
// NoCloud seed: its volume is labelled CIDATA and Linux reads the names lowercased.
const isoSector = 2048

type isoFile struct {
	name string
	data []byte
}

// seedISO builds the image. Names must be ASCII letters, digits, dots or hyphens.
func seedISO(label string, files map[string][]byte) ([]byte, error) {
	entries := make([]isoFile, 0, len(files))
	for name, data := range files {
		if name == "" || len(name) > 30 || strings.Trim(strings.ToUpper(name), "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.-") != "" {
			return nil, errors.New("seed file name is invalid")
		}
		entries = append(entries, isoFile{name: strings.ToUpper(name) + ";1", data: data})
	}
	sort.Slice(entries, func(a, b int) bool { return entries[a].name < entries[b].name })

	// System area, volume descriptors, both path tables, the root directory, then the files.
	const pathL, pathM, root = 18, 19, 20
	extents := make([]int, len(entries))
	next := root + 1
	for index, entry := range entries {
		extents[index] = next
		next += sectors(len(entry.data))
	}
	image := make([]byte, next*isoSector)

	directory := image[root*isoSector : (root+1)*isoSector]
	at := 0
	for _, record := range [][]byte{directoryRecord([]byte{0}, root, isoSector, true), directoryRecord([]byte{1}, root, isoSector, true)} {
		at += copy(directory[at:], record)
	}
	for index, entry := range entries {
		record := directoryRecord([]byte(entry.name), extents[index], len(entry.data), false)
		if at+len(record) > isoSector {
			return nil, errors.New("seed files do not fit the root directory")
		}
		at += copy(directory[at:], record)
		copy(image[extents[index]*isoSector:], entry.data)
	}

	pathEntry := func(order binary.ByteOrder) []byte {
		entry := make([]byte, 10)
		entry[0] = 1
		order.PutUint32(entry[2:], root)
		order.PutUint16(entry[6:], 1)
		return entry
	}
	copy(image[pathL*isoSector:], pathEntry(binary.LittleEndian))
	copy(image[pathM*isoSector:], pathEntry(binary.BigEndian))

	primary := image[16*isoSector : 17*isoSector]
	primary[0] = 1
	copy(primary[1:], "CD001")
	primary[6] = 1
	padded(primary[8:40], "")
	padded(primary[40:72], strings.ToUpper(label))
	bothEndian32(primary[80:], next)
	bothEndian16(primary[120:], 1)
	bothEndian16(primary[124:], 1)
	bothEndian16(primary[128:], isoSector)
	bothEndian32(primary[132:], 10)
	binary.LittleEndian.PutUint32(primary[140:], pathL)
	binary.BigEndian.PutUint32(primary[148:], pathM)
	copy(primary[156:], directoryRecord([]byte{0}, root, isoSector, true))
	padded(primary[190:813], "")
	for _, date := range []int{813, 830, 847, 864} {
		copy(primary[date:], "0000000000000000")
	}
	primary[881] = 1

	terminator := image[17*isoSector : 18*isoSector]
	terminator[0] = 255
	copy(terminator[1:], "CD001")
	terminator[6] = 1
	return image, nil
}

func directoryRecord(name []byte, extent, size int, directory bool) []byte {
	length := 33 + len(name)
	if length%2 == 1 {
		length++
	}
	record := make([]byte, length)
	record[0] = byte(length)
	bothEndian32(record[2:], extent)
	bothEndian32(record[10:], size)
	// 1 January 2000, UTC: the seed is built for one install, its date is irrelevant.
	copy(record[18:], []byte{100, 1, 1, 0, 0, 0, 0})
	if directory {
		record[25] = 2
	}
	bothEndian16(record[28:], 1)
	record[32] = byte(len(name))
	copy(record[33:], name)
	return record
}

func sectors(size int) int {
	return max(1, (size+isoSector-1)/isoSector)
}

func padded(target []byte, value string) {
	for index := range target {
		target[index] = ' '
	}
	copy(target, value)
}

func bothEndian16(target []byte, value int) {
	binary.LittleEndian.PutUint16(target, uint16(value))
	binary.BigEndian.PutUint16(target[2:], uint16(value))
}

func bothEndian32(target []byte, value int) {
	binary.LittleEndian.PutUint32(target, uint32(value))
	binary.BigEndian.PutUint32(target[4:], uint32(value))
}
