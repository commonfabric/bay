package docketwrite

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/commonfabric/bay/internal/docket"
)

// A place is a string of the characters 0-9 and a-z, read as the digits of
// a fraction in base 36, with no 0 at its end. Siblings sort by place.
const placeDigits = idChars

// placeLimit is the longest place an item is given before its siblings are
// spaced again.
const placeLimit = 8

var placeRe = regexp.MustCompile(`^[0-9a-z]*[1-9a-z]$`)

// lastPlace returns the place of a new item after its siblings, which are
// in order. When the last sibling has no place to follow, every sibling is
// written with a new one.
func (s store) lastPlace(siblings []docket.Item) (string, error) {
	if len(siblings) == 0 {
		return placeAfter(""), nil
	}
	if last := siblings[len(siblings)-1].Place; placeRe.MatchString(last) {
		if place := placeAfter(last); len(place) <= placeLimit {
			return place, nil
		}
	}
	places := spreadPlaces(len(siblings) + 1)
	for k, sibling := range siblings {
		if err := s.setPlace(sibling.ID, places[k]); err != nil {
			return "", err
		}
	}
	return places[len(siblings)], nil
}

// placeAfter is the shortest place after last, or the middle one when last
// is "".
func placeAfter(last string) string {
	if last == "" {
		return placeDigits[len(placeDigits)/2 : len(placeDigits)/2+1]
	}
	for k := range len(last) {
		if last[k] != placeDigits[len(placeDigits)-1] {
			next := strings.IndexByte(placeDigits, last[k]) + 1
			return last[:k] + placeDigits[next:next+1]
		}
	}
	return last + placeDigits[1:2]
}

// spreadPlaces returns count places in order, as far apart as places of one
// length allow.
func spreadPlaces(count int) []string {
	base := len(placeDigits)
	width, room := 1, base
	for room < count+1 {
		width, room = width+1, room*base
	}
	out := make([]string, count)
	for k := range out {
		n := (k + 1) * room / (count + 1)
		digits := make([]byte, width)
		for d := width - 1; d >= 0; d-- {
			digits[d], n = placeDigits[n%base], n/base
		}
		out[k] = strings.TrimRight(string(digits), "0")
	}
	return out
}

// setPlace changes the place in an item's file and keeps every other field,
// known to this program or not.
func (s store) setPlace(id, place string) error {
	path := filepath.Join(s.dir, "items", id, "item.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var item map[string]any
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if err := d.Decode(&item); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	item["place"] = place
	return s.writeItem(item)
}
