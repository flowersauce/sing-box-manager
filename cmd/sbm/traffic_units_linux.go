package main

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

var iecUnits = [...]string{"B", "KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}

// sing-box's API CLI calls byteformats.FormatBytes (base 1000) for traffic.
// Its memory formatter uses base 1024 with the same suffixes; never apply
// this conversion to untyped CLI output, log text or connection names.
var trafficQuantity = regexp.MustCompile(`[0-9]+(?:\.[0-9]+)?\s*(?:[kKMGTPE]i?B|B)\b`)

func trafficBytes(text string) (float64, bool) {
	i := strings.IndexFunc(text, unicode.IsLetter)
	if i < 1 {
		return 0, false
	}
	n, err := strconv.ParseFloat(strings.TrimSpace(text[:i]), 64)
	if err != nil || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, false
	}
	unit := text[i:]
	if !strings.HasSuffix(unit, "B") {
		return 0, false
	}
	for power, binary := range iecUnits {
		if strings.EqualFold(unit, binary) {
			v := math.Ldexp(n, 10*power)
			return v, !math.IsInf(v, 0)
		}
		if strings.EqualFold(unit, strings.Replace(binary, "i", "", 1)) {
			v := n * math.Pow10(3*power)
			return v, !math.IsInf(v, 0)
		}
	}
	return 0, false
}

func bytesPerSecond(rate string) (float64, bool) {
	raw, ok := strings.CutSuffix(rate, "/s")
	if !ok {
		return 0, false
	}
	return trafficBytes(raw)
}

func iecTrafficText(raw string) string {
	return trafficQuantity.ReplaceAllStringFunc(raw, func(token string) string {
		n, ok := trafficBytes(token)
		if !ok {
			return token
		}
		i := 0
		for n >= 1024 && i < len(iecUnits)-1 {
			n /= 1024
			i++
		}
		n = math.Round(n*10) / 10
		if n == 1024 && i < len(iecUnits)-1 {
			i++
			n = 1
		}
		return strconv.FormatFloat(n, 'f', -1, 64) + " " + iecUnits[i]
	})
}
