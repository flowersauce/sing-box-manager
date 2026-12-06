package main

import (
	"bufio"
	"context"
	"io"
	"strings"
)

type watchKey int

const (
	keyIgnore watchKey = iota
	keyPause
	keyUp
	keyDown
	keyPageUp
	keyPageDown
	keyQuit
	keyCopy
)

// Read a byte stream: wheel and cursor reports may straddle reads or arrive together.
func readWatchKeys(ctx context.Context, input io.Reader, keys chan<- watchKey) {
	defer close(keys)
	reader := bufio.NewReader(input)
	var seq []byte
	for {
		b, err := reader.ReadByte()
		if err != nil {
			return
		}
		key := keyIgnore
		switch {
		case b == 3:
			key = keyQuit
		case b == 0x1b:
			seq = append(seq[:0], b)
		case len(seq) == 1 && (b == '[' || b == 'O'):
			seq = append(seq, b)
		case string(seq) == "\x1b[" && b == 'M':
			// Terminals without SGR support send three raw X10 bytes.
			var report [3]byte
			if _, err := io.ReadFull(reader, report[:]); err != nil {
				return
			}
			switch report[0] {
			case 32 + 64:
				key = keyUp
			case 32 + 65:
				key = keyDown
			}
			seq = seq[:0]
		case len(seq) >= 2 && b >= 0x40 && b <= 0x7e:
			key = watchSequence(string(seq[2:]), b)
			seq = seq[:0]
		case len(seq) >= 2 && b >= 0x20 && b < 0x40 && len(seq) < 64:
			seq = append(seq, b)
		default:
			seq = seq[:0]
			if b == 'y' {
				key = keyCopy
			} else if b == ' ' {
				key = keyPause
			}
		}
		if key != keyIgnore {
			select {
			case keys <- key:
			case <-ctx.Done():
				return
			}
		}
	}
}

func watchSequence(params string, end byte) watchKey {
	switch end {
	case 'A':
		return keyUp
	case 'B':
		return keyDown
	case '~':
		switch params {
		case "5":
			return keyPageUp
		case "6":
			return keyPageDown
		}
	case 'M':
		// SGR mouse press: <button;column;rowM. Ignore clicks and releases.
		button, _, _ := strings.Cut(params, ";")
		switch button {
		case "<64":
			return keyUp
		case "<65":
			return keyDown
		}
	}
	return keyIgnore
}
