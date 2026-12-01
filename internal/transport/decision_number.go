package transport

import (
	"strconv"
	"strings"
)

func canonicalSourceNumber(number string) (string, bool) {
	negative := strings.HasPrefix(number, "-")
	if negative {
		number = number[1:]
	}
	exponent := 0
	if i := strings.IndexAny(number, "eE"); i >= 0 {
		n, err := strconv.Atoi(number[i+1:])
		if err != nil || n < -(1<<20) || n > 1<<20 {
			return "", false
		}
		exponent = n
		number = number[:i]
	}
	point := strings.IndexByte(number, '.')
	if point < 0 {
		point = len(number)
	} else {
		number = number[:point] + number[point+1:]
	}
	point += exponent
	leading := len(number) - len(strings.TrimLeft(number, "0"))
	number = number[leading:]
	point -= leading
	if number == "" {
		return "0", true
	}
	number = strings.TrimRight(number, "0")
	if point > 1<<20 || point < -(1<<20) {
		return "", false
	}
	var result string
	switch {
	case point <= 0:
		result = "0." + strings.Repeat("0", -point) + number
	case point >= len(number):
		result = number + strings.Repeat("0", point-len(number))
	default:
		result = number[:point] + "." + number[point:]
	}
	if negative {
		result = "-" + result
	}
	return result, true
}
