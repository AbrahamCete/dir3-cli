package dir3

import "io"

const (
	// maxXMLToken bounds one tag, text, comment, CDATA section, or instruction in bytes.
	// An Excel cell holds at most 32,767 characters.
	maxXMLToken = 64 << 10
	// maxXMLDepth bounds open elements. Spreadsheet parts use fewer than ten.
	maxXMLDepth = 64
)

var (
	errXMLToken   = &formatError{"an XLSX entry has an oversized XML token"}
	errXMLDepth   = &formatError{"the XML elements of an XLSX entry are nested too deeply"}
	errXMLDoctype = &formatError{"the XLSX file contains a document type declaration"}
)

type xmlState uint8

const (
	inText        xmlState = iota
	inOpen                 // after "<"
	inTag                  // start or end tag
	inQuote                // attribute value
	inBang                 // after "<!"
	inComment              // <!-- -->
	inCDATA                // <![CDATA[ ]]>
	inInstruction          // <? ?>
)

// tokenLimiter fails when one XML token is longer than maxXMLToken. encoding/xml builds a
// whole token, with every attribute, before it returns it, so the limit has to come first.
// It only finds where tokens end; the decoder still checks that the XML is valid.
type tokenLimiter struct {
	r     io.Reader
	err   error
	state xmlState
	size  int     // bytes of the current token
	quote byte    // delimiter of the current attribute value
	mark  string  // rest of the "--" or "[CDATA[" that is expected after "<!"
	tail  [2]byte // last two bytes inside a comment, CDATA section, or instruction
}

func (l *tokenLimiter) Read(p []byte) (int, error) {
	if l.err != nil {
		return 0, l.err
	}
	n, err := l.r.Read(p)
	for i, b := range p[:n] {
		if l.err = l.step(b); l.err != nil {
			return i, l.err
		}
	}
	return n, err
}

func (l *tokenLimiter) step(b byte) error {
	if l.state == inText && b == '<' {
		l.state, l.size = inOpen, 1
		return nil
	}
	if l.size++; l.size > maxXMLToken {
		return errXMLToken
	}
	switch l.state {
	case inOpen:
		switch b {
		case '!':
			l.state, l.mark = inBang, ""
		case '?':
			l.enter(inInstruction)
		case '>':
			l.end()
		default:
			l.state = inTag
		}
	case inTag:
		switch b {
		case '"', '\'':
			l.state, l.quote = inQuote, b
		case '>':
			l.end()
		}
	case inQuote:
		if b == l.quote {
			l.state = inTag
		}
	case inBang:
		return l.bang(b)
	case inComment, inCDATA, inInstruction:
		if b == '>' && l.closes() {
			l.end()
			return nil
		}
		l.tail = [2]byte{l.tail[1], b}
	}
	return nil
}

// bang tells comments and CDATA sections from declarations, which are not accepted.
func (l *tokenLimiter) bang(b byte) error {
	if l.mark == "" {
		l.mark = "[CDATA["
		if b == '-' {
			l.mark = "--"
		}
	}
	if b != l.mark[0] {
		return errXMLDoctype
	}
	if l.mark = l.mark[1:]; l.mark == "" {
		if b == '-' {
			l.enter(inComment)
		} else {
			l.enter(inCDATA)
		}
	}
	return nil
}

func (l *tokenLimiter) closes() bool {
	switch l.state {
	case inComment:
		return l.tail == [2]byte{'-', '-'}
	case inCDATA:
		return l.tail == [2]byte{']', ']'}
	}
	return l.tail[1] == '?'
}

func (l *tokenLimiter) enter(s xmlState) { l.state, l.tail = s, [2]byte{} }

func (l *tokenLimiter) end() { l.state, l.size = inText, 0 }
