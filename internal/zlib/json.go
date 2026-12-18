package zlib

import (
	"bytes"
	"encoding/json"
	"strings"
)

// text is a JSON value read as a string. The API sends the same field as a
// string in one answer and a number in another, and null for one it lacks;
// a number is kept as written, and null, true, false or an object read as "".
type text string

func (t *text) UnmarshalJSON(b []byte) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return err
	}
	switch v := v.(type) {
	case string:
		*t = text(strings.TrimSpace(v))
	case json.Number:
		*t = text(v.String())
	default:
		*t = ""
	}
	return nil
}

// flag is a JSON value read as true or false. The API sends 1 and 0, but true
// and false are taken too, as is either number as a string.
type flag bool

func (f *flag) UnmarshalJSON(b []byte) error {
	var t text
	if err := t.UnmarshalJSON(b); err != nil {
		return err
	}
	*f = t == "1" || string(b) == "true"
	return nil
}
