// SPDX-License-Identifier: GPL-2.0-or-later

package agent

import "strings"

// A small reader for shell command lines. It understands what the approval policy needs in order to
// know which programs a command runs and with which arguments: quoting, separators, pipes,
// redirections, here-documents and substitutions. It is not a shell: it expands nothing.

// shWord is one word after quoting is removed.
type shWord struct {
	text string
	// dynamic means part of the word is only known when the command runs ($NAME, $(...), `...`).
	dynamic bool
	// subs are the command lines inside the word's substitutions: $(...), `...`, <(...) and >(...).
	subs []string
}

// shCommand is one simple command.
type shCommand struct {
	words []shWord
	// piped says the command reads what the one before it in the line writes.
	piped bool
	// stdin is text given to the command in the line itself (a here-document or here-string).
	stdin    string
	hasStdin bool
	// writes are the files the command's output is redirected to.
	writes []string
}

type shReader struct {
	s       string
	i       int
	pending []pendingDoc // here-documents whose text starts after the next newline
	bad     bool
	// arithmetic says the parentheses being read are $((...)), where << shifts.
	arithmetic bool
}

type pendingDoc struct {
	cmd       int // index of the command it belongs to
	end       string
	stripTabs bool
}

// readShell splits a command line into its simple commands. ok is false when it does not read as a
// complete command line (an unclosed quote, say).
func readShell(src string) (cmds []shCommand, ok bool) {
	r := &shReader{s: src}
	cur := shCommand{}
	nextPiped := false
	end := func() {
		if len(cur.words) > 0 || cur.hasStdin || len(cur.writes) > 0 {
			cmds = append(cmds, cur)
		}
		cur = shCommand{piped: nextPiped}
		nextPiped = false
	}
	for r.i < len(r.s) && !r.bad {
		c := r.s[r.i]
		switch {
		case c == ' ' || c == '\t' || c == '\r':
			r.i++
		case c == '\\' && r.i+1 < len(r.s) && r.s[r.i+1] == '\n':
			r.i += 2
		case c == '#':
			for r.i < len(r.s) && r.s[r.i] != '\n' {
				r.i++
			}
		case c == '\n':
			r.i++
			end()
			r.readDocs(cmds)
		case c == ';' || c == ')' || c == '(':
			r.i++
			end()
		case c == '&':
			if r.at("&>") {
				r.i++
				if r.at(">>") {
					r.i++
				}
				r.i++
				cur.writes = append(cur.writes, r.target().text)
				continue
			}
			r.i++
			if r.at("&") {
				r.i++
			}
			end()
		case c == '|':
			r.i++
			if r.at("|") {
				r.i++
			} else {
				if r.at("&") {
					r.i++
				}
				nextPiped = true
			}
			end()
		case (c == '<' || c == '>') && !r.at("<(") && !r.at(">("):
			r.redirect(&cur, len(cmds))
		case c >= '0' && c <= '9' && r.fdRedirect():
			for r.s[r.i] >= '0' && r.s[r.i] <= '9' {
				r.i++
			}
			r.redirect(&cur, len(cmds))
		default:
			cur.words = append(cur.words, r.word())
		}
	}
	end()
	if len(r.pending) > 0 {
		r.bad = true
	}
	return cmds, !r.bad
}

func (r *shReader) at(p string) bool { return strings.HasPrefix(r.s[r.i:], p) }

// fdRedirect says whether the digits here are a file descriptor in front of a redirection (2>file).
func (r *shReader) fdRedirect() bool {
	j := r.i
	for j < len(r.s) && r.s[j] >= '0' && r.s[j] <= '9' {
		j++
	}
	return j < len(r.s) && (r.s[j] == '<' || r.s[j] == '>')
}

func (r *shReader) redirect(cur *shCommand, index int) {
	switch {
	case r.at("<<<"):
		r.i += 3
		w := r.target()
		cur.stdin, cur.hasStdin = w.text, true
		if w.dynamic {
			cur.words = append(cur.words, shWord{dynamic: true, subs: w.subs})
		}
	case r.at("<<"):
		r.i += 2
		d := pendingDoc{cmd: index}
		if r.at("-") {
			r.i++
			d.stripTabs = true
		}
		d.end = r.target().text
		cur.hasStdin = true
		r.pending = append(r.pending, d)
	default:
		out := r.s[r.i] == '>'
		r.i++
		for r.i < len(r.s) && strings.IndexByte("<>&|", r.s[r.i]) >= 0 && !r.at("<(") && !r.at(">(") {
			out = out || r.s[r.i] == '>'
			r.i++
		}
		w := r.target()
		if out {
			cur.writes = append(cur.writes, w.text)
		}
		if len(w.subs) > 0 { // `< <(command)`: the command feeds this one
			cur.words = append(cur.words, shWord{dynamic: true, subs: w.subs})
		}
	}
}

func (r *shReader) target() shWord {
	for r.i < len(r.s) && (r.s[r.i] == ' ' || r.s[r.i] == '\t') {
		r.i++
	}
	return r.word()
}

// readDocs takes the here-documents that start here and gives each to its command.
func (r *shReader) readDocs(cmds []shCommand) {
	for _, d := range r.pending {
		var b strings.Builder
		for {
			if r.i >= len(r.s) {
				r.bad = true
				return
			}
			line := r.s[r.i:]
			if n := strings.IndexByte(line, '\n'); n >= 0 {
				line = line[:n]
				r.i += n + 1
			} else {
				r.i = len(r.s)
			}
			if d.stripTabs {
				line = strings.TrimLeft(line, "\t")
			}
			if line == d.end {
				break
			}
			b.WriteString(line + "\n")
		}
		if d.cmd < len(cmds) {
			cmds[d.cmd].stdin += b.String()
		}
	}
	r.pending = nil
}

// word reads one word. It always moves forward.
func (r *shReader) word() shWord {
	var w shWord
	var b strings.Builder
	start := r.i
	for r.i < len(r.s) && !r.bad {
		c := r.s[r.i]
		switch {
		case r.at("<(") || r.at(">("):
			r.i++
			w.subs = append(w.subs, r.parens())
			w.dynamic = true
			b.WriteString("$()")
		case strings.IndexByte(" \t\r\n;&|()<>", c) >= 0:
			if r.i == start {
				r.i++ // not a word at all: do not stand still
			}
			w.text = b.String()
			return w
		case c == '\\':
			r.i++
			if r.i < len(r.s) {
				if r.s[r.i] != '\n' {
					b.WriteByte(r.s[r.i])
				}
				r.i++
			}
		case c == '\'':
			b.WriteString(r.until('\''))
		case r.at("$'"):
			r.i++
			b.WriteString(r.ansi())
		case c == '"' || r.at(`$"`):
			if c == '$' {
				r.i++
			}
			r.i++
			for {
				if r.i >= len(r.s) {
					r.bad = true
					break
				}
				q := r.s[r.i]
				if q == '"' {
					r.i++
					break
				}
				if q == '\\' && r.i+1 < len(r.s) && strings.IndexByte("\\\"$`\n", r.s[r.i+1]) >= 0 {
					if r.s[r.i+1] != '\n' {
						b.WriteByte(r.s[r.i+1])
					}
					r.i += 2
					continue
				}
				if q == '$' || q == '`' {
					r.expansion(&w, &b)
					continue
				}
				b.WriteByte(q)
				r.i++
			}
		case c == '$' || c == '`':
			r.expansion(&w, &b)
		default:
			b.WriteByte(c)
			r.i++
		}
	}
	w.text = b.String()
	return w
}

// until reads a quoted run with no escapes; r.i is on the opening quote.
func (r *shReader) until(q byte) string {
	n := strings.IndexByte(r.s[r.i+1:], q)
	if n < 0 {
		r.bad = true
		r.i = len(r.s)
		return ""
	}
	t := r.s[r.i+1 : r.i+1+n]
	r.i += n + 2
	return t
}

// ansi reads a $'...' string. Its escapes can spell any character, so a word with one that is not
// simple is treated as unknown by keeping a marker no program name or option contains.
func (r *shReader) ansi() string {
	var b strings.Builder
	r.i++
	for r.i < len(r.s) {
		c := r.s[r.i]
		if c == '\'' {
			r.i++
			return b.String()
		}
		if c == '\\' && r.i+1 < len(r.s) {
			r.i++
			switch e := r.s[r.i]; e {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case '\\', '\'', '"':
				b.WriteByte(e)
			default:
				b.WriteByte('$')
			}
			r.i++
			continue
		}
		b.WriteByte(c)
		r.i++
	}
	r.bad = true
	return b.String()
}

// expansion reads $NAME, ${...}, $(...), $((...)) or `...`.
func (r *shReader) expansion(w *shWord, b *strings.Builder) {
	if r.s[r.i] == '`' {
		j := r.i + 1
		for j < len(r.s) && r.s[j] != '`' {
			if r.s[j] == '\\' {
				j++
			}
			j++
		}
		if j >= len(r.s) {
			r.bad = true
			r.i = len(r.s)
			return
		}
		w.subs = append(w.subs, strings.ReplaceAll(r.s[r.i+1:j], "\\`", "`"))
		w.dynamic = true
		b.WriteString("$()")
		r.i = j + 1
		return
	}
	r.i++ // the dollar
	switch {
	case r.at("(("):
		r.arithmetic = true
		r.parens() // no command of its own
		r.arithmetic = false
		w.dynamic = true
		b.WriteString("$()")
	case r.at("("):
		w.subs = append(w.subs, r.parens())
		w.dynamic = true
		b.WriteString("$()")
	case r.at("{"):
		depth := 0
		j := r.i
		for ; j < len(r.s); j++ {
			if r.s[j] == '{' {
				depth++
			} else if r.s[j] == '}' {
				if depth--; depth == 0 {
					break
				}
			}
		}
		if j >= len(r.s) {
			r.bad = true
			r.i = len(r.s)
			return
		}
		inner := r.s[r.i+1 : j]
		// a default value can hold a command: ${X:-$(command)}
		if k := strings.Index(inner, "$("); k >= 0 {
			in := &shReader{s: inner, i: k + 1}
			w.subs = append(w.subs, in.parens())
		}
		w.dynamic = true
		b.WriteString("${" + inner + "}")
		r.i = j + 1
	default:
		b.WriteByte('$')
		for r.i < len(r.s) && (r.s[r.i] == '_' || r.s[r.i] >= '0' && r.s[r.i] <= '9' || r.s[r.i]|0x20 >= 'a' && r.s[r.i]|0x20 <= 'z') {
			b.WriteByte(r.s[r.i])
			r.i++
			w.dynamic = true
		}
	}
}

// parens returns what is between the parenthesis here and the one that closes it.
func (r *shReader) parens() string {
	start := r.i + 1
	depth := 0
	var docs []pendingDoc
	for r.i < len(r.s) {
		switch r.s[r.i] {
		case '\\':
			r.i++
		case '<': // the text of a here-document can hold any quote or bracket
			if r.at("<<<") {
				r.i += 2
			} else if r.at("<<") && !r.arithmetic {
				r.i += 2
				d := pendingDoc{}
				if r.at("-") {
					r.i++
					d.stripTabs = true
				}
				d.end = r.target().text
				docs = append(docs, d)
				continue
			}
		case '\n':
			if len(docs) > 0 {
				r.i++
				keep := r.pending
				r.pending = docs
				r.readDocs(nil)
				r.pending, docs = keep, nil
				if r.bad {
					return r.s[start:]
				}
				continue
			}
		case '\'':
			r.until('\'')
			if r.bad {
				return r.s[start:]
			}
			continue
		case '"':
			for r.i++; r.i < len(r.s) && r.s[r.i] != '"'; r.i++ {
				if r.s[r.i] == '\\' {
					r.i++
				} else if r.at("$(") {
					r.i++
					r.parens()
					r.i--
				}
			}
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				r.i++
				return r.s[start : r.i-1]
			}
		}
		r.i++
	}
	r.bad = true
	r.i = len(r.s)
	if start > len(r.s) {
		return ""
	}
	return r.s[start:]
}
