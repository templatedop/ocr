package sbicrypto

import (
	"strings"
)

// Separator is the delimiter between name=value pairs in the SBI request
// string.
const Separator = "|"

// Field is one name=value pair of the pipe-delimited request string. A slice of
// Field is used rather than a map because ORDER IS PART OF THE CONTRACT: the
// MD5 checksum is computed over the concatenated string exactly as sent, so
// reordering the fields invalidates it.
type Field struct {
	Name  string
	Value string
}

// BuildPipeString joins fields into `name=value|name=value|...`.
//
// Empty-valued fields are retained (SBI's own examples include empty optional
// parameters such as FnlColltnDt, and dropping them changes the checksum
// input). Callers that want a field omitted entirely must not append it.
//
// merchant_code must NOT be among the fields: it is posted in clear alongside
// encdata and is excluded from the checksum (plan §4.1 step 1).
func BuildPipeString(fields []Field) string {
	var b strings.Builder
	for i, f := range fields {
		if i > 0 {
			b.WriteString(Separator)
		}
		b.WriteString(f.Name)
		b.WriteString("=")
		b.WriteString(f.Value)
	}
	return b.String()
}

// AppendChecksum computes MD5 over s and appends `|checkSum=<md5>`, returning
// the complete plaintext to encrypt.
func AppendChecksum(s string) string {
	return s + Separator + ChecksumField + "=" + MD5Hex(s)
}

// SplitChecksum splits a checksummed string into the part the digest was
// computed over and the digest itself. ok is false when no checkSum segment is
// present.
//
// The LAST occurrence of the separator + ChecksumField is used, so a value that
// happens to contain the literal text "checkSum=" cannot shift the split point.
func SplitChecksum(s string) (base, checksum string, ok bool) {
	marker := Separator + ChecksumField + "="
	idx := strings.LastIndex(s, marker)
	if idx < 0 {
		return s, "", false
	}
	return s[:idx], s[idx+len(marker):], true
}

// VerifyChecksum recomputes the MD5 over everything preceding the checkSum
// segment and compares it with the transmitted digest.
//
// Per plan §4.5, a response's `status` MUST NOT be read unless this returns
// true — fail closed. A payload with no checkSum segment at all returns false;
// an absent checksum is not a pass.
func VerifyChecksum(s string) bool {
	base, transmitted, ok := SplitChecksum(s)
	if !ok {
		return false
	}
	return EqualChecksum(MD5Hex(base), transmitted)
}

// ParsePipeString parses `name=value|name=value|...` into an ordered slice and
// a lookup map.
//
// Only the FIRST `=` in a segment is treated as the delimiter, so values that
// contain `=` (base64-ish reference ids, for example) survive intact. Names are
// trimmed of surrounding whitespace; values are not, because a trailing space
// can be significant in a fixed-width bank field.
//
// The map keys are the names exactly as received. Callers matching SBI's
// display-style names ("Debtor AccNo") should use Lookup, which is
// case/space-insensitive.
func ParsePipeString(s string) ([]Field, map[string]string) {
	segments := strings.Split(s, Separator)
	fields := make([]Field, 0, len(segments))
	values := make(map[string]string, len(segments))

	for _, seg := range segments {
		if seg == "" {
			continue
		}
		name, value, found := strings.Cut(seg, "=")
		name = strings.TrimSpace(name)
		if !found {
			// A segment with no '=' is malformed; keep it as a
			// valueless field so the raw payload can still be audited.
			if name == "" {
				continue
			}
			fields = append(fields, Field{Name: name})
			values[name] = ""
			continue
		}
		fields = append(fields, Field{Name: name, Value: value})
		values[name] = value
	}
	return fields, values
}

// Lookup fetches a value from a ParsePipeString map tolerantly: exact match
// first, then a normalised match that ignores case, spaces and underscores.
//
// This exists because the SRGD tables document the NPCI block with display
// names containing spaces ("Debtor AccNo", "Customer email address") while the
// actual wire names are unconfirmed — see plan §11 open question 1. Tolerant
// reads on the INBOUND side cost nothing and stop a casing surprise from
// failing an otherwise valid response.
func Lookup(values map[string]string, name string) (string, bool) {
	if v, ok := values[name]; ok {
		return v, true
	}
	target := normaliseName(name)
	for k, v := range values {
		if normaliseName(k) == target {
			return v, true
		}
	}
	return "", false
}

// normaliseName lowercases and strips spaces, underscores and hyphens.
func normaliseName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch r {
		case ' ', '_', '-', '/', '.':
			continue
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
