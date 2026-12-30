package ratehdr

import (
	"errors"
	"strconv"
	"strings"
)

// A minimal parser for RFC 9651 structured field Lists, enough for the
// RateLimit and RateLimit-Policy fields. Inner lists are rejected; byte
// sequences are kept as their base64 text.
//
// https://www.rfc-editor.org/rfc/rfc9651#section-4.2

var errSF = errors.New("ratehdr: malformed structured field")

type sfItem struct {
	value  string // token or string value of the item
	quota  int64  // quota for an integer list member
	params map[string]sfBare
}

type sfBare struct {
	kind byte // 'i' integer, 'd' decimal, 's' string, 't' token, 'b' bytes, '?' boolean
	i    int64
	s    string
}

func (it sfItem) intParam(k string) (int64, bool) {
	p, ok := it.params[k]
	if !ok || p.kind != 'i' || p.i < 0 {
		return 0, false
	}
	return p.i, true
}

func (it sfItem) strParam(k string) (string, bool) {
	p, ok := it.params[k]
	if !ok || (p.kind != 's' && p.kind != 't') {
		return "", false
	}
	return p.s, true
}

type sfParser struct {
	s string
	i int
}

func parseSFList(s string, integerItems bool) ([]sfItem, error) {
	p := &sfParser{s: s}
	p.skipSP()
	var out []sfItem
	for p.i < len(p.s) {
		it, err := p.item(integerItems)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
		p.skipOWS()
		if p.i >= len(p.s) {
			return out, nil
		}
		if p.s[p.i] != ',' {
			return nil, errSF
		}
		p.i++
		p.skipOWS()
		if p.i >= len(p.s) {
			return nil, errSF // trailing comma
		}
	}
	return out, nil
}

func (p *sfParser) skipSP() {
	for p.i < len(p.s) && p.s[p.i] == ' ' {
		p.i++
	}
}

func (p *sfParser) skipOWS() {
	for p.i < len(p.s) && (p.s[p.i] == ' ' || p.s[p.i] == '\t') {
		p.i++
	}
}

func (p *sfParser) item(integerItems bool) (sfItem, error) {
	b, err := p.bare()
	if err != nil {
		return sfItem{}, err
	}
	// Draft 12 only allows Tokens or Strings as list members; the draft 06
	// RateLimit-Policy is a list of non-negative Integers.
	if integerItems {
		if b.kind != 'i' || b.i < 0 {
			return sfItem{}, errSF
		}
	} else if b.kind != 's' && b.kind != 't' {
		return sfItem{}, errSF
	}
	it := sfItem{value: b.s, quota: b.i}
	for p.i < len(p.s) && p.s[p.i] == ';' {
		p.i++
		p.skipSP()
		k, err := p.key()
		if err != nil {
			return sfItem{}, err
		}
		v := sfBare{kind: '?', i: 1}
		if p.i < len(p.s) && p.s[p.i] == '=' {
			p.i++
			if v, err = p.bare(); err != nil {
				return sfItem{}, err
			}
		}
		if it.params == nil {
			it.params = map[string]sfBare{}
		}
		it.params[k] = v // last one wins, per RFC 9651
	}
	return it, nil
}

func (p *sfParser) key() (string, error) {
	start := p.i
	if p.i >= len(p.s) {
		return "", errSF
	}
	c := p.s[p.i]
	if !(c >= 'a' && c <= 'z') && c != '*' {
		return "", errSF
	}
	p.i++
	for p.i < len(p.s) {
		c := p.s[p.i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.' || c == '*' {
			p.i++
			continue
		}
		break
	}
	return p.s[start:p.i], nil
}

func (p *sfParser) bare() (sfBare, error) {
	if p.i >= len(p.s) {
		return sfBare{}, errSF
	}
	c := p.s[p.i]
	switch {
	case c == '-' || (c >= '0' && c <= '9'):
		return p.number()
	case c == '"':
		return p.str()
	case c == '*' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z'):
		return p.token(), nil
	case c == ':':
		return p.bytes()
	case c == '?':
		if p.i+1 < len(p.s) && (p.s[p.i+1] == '0' || p.s[p.i+1] == '1') {
			v := int64(p.s[p.i+1] - '0')
			p.i += 2
			return sfBare{kind: '?', i: v}, nil
		}
		return sfBare{}, errSF
	}
	return sfBare{}, errSF
}

func (p *sfParser) number() (sfBare, error) {
	start := p.i
	if p.s[p.i] == '-' {
		p.i++
	}
	digits, dot := 0, -1
	for p.i < len(p.s) {
		c := p.s[p.i]
		if c >= '0' && c <= '9' {
			digits++
			p.i++
			continue
		}
		if c == '.' && dot < 0 {
			dot = digits
			p.i++
			continue
		}
		break
	}
	num := p.s[start:p.i]
	if digits == 0 {
		return sfBare{}, errSF
	}
	if dot < 0 {
		if digits > 15 {
			return sfBare{}, errSF
		}
		n, err := strconv.ParseInt(num, 10, 64)
		if err != nil {
			return sfBare{}, errSF
		}
		return sfBare{kind: 'i', i: n}, nil
	}
	if dot == 0 || dot > 12 || digits-dot == 0 || digits-dot > 3 {
		return sfBare{}, errSF
	}
	return sfBare{kind: 'd', s: num}, nil
}

func (p *sfParser) str() (sfBare, error) {
	p.i++ // opening quote
	var b strings.Builder
	for p.i < len(p.s) {
		c := p.s[p.i]
		p.i++
		switch {
		case c == '\\':
			if p.i >= len(p.s) {
				return sfBare{}, errSF
			}
			n := p.s[p.i]
			if n != '"' && n != '\\' {
				return sfBare{}, errSF
			}
			b.WriteByte(n)
			p.i++
		case c == '"':
			return sfBare{kind: 's', s: b.String()}, nil
		case c < 0x20 || c > 0x7e:
			return sfBare{}, errSF
		default:
			b.WriteByte(c)
		}
	}
	return sfBare{}, errSF
}

func (p *sfParser) token() sfBare {
	start := p.i
	p.i++
	for p.i < len(p.s) && isTChar(p.s[p.i]) {
		p.i++
	}
	return sfBare{kind: 't', s: p.s[start:p.i]}
}

func isTChar(c byte) bool {
	if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
		return true
	}
	return strings.IndexByte("!#$%&'*+-.^_`|~:/", c) >= 0
}

func (p *sfParser) bytes() (sfBare, error) {
	p.i++
	start := p.i
	for p.i < len(p.s) && p.s[p.i] != ':' {
		c := p.s[p.i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '+' || c == '/' || c == '=') {
			return sfBare{}, errSF
		}
		p.i++
	}
	if p.i >= len(p.s) {
		return sfBare{}, errSF
	}
	v := p.s[start:p.i]
	p.i++
	return sfBare{kind: 'b', s: v}, nil
}
