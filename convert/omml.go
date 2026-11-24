package convert

import (
	"strings"
	"unicode/utf8"
)

// Word stores equations as Office Math Markup (OMML). Models read LaTeX
// fluently, so equations become LaTeX: inline as $…$, and a display
// equation (m:oMathPara) as a $$…$$ block.

// ommlLaTeX converts an m:oMath element to LaTeX.
func ommlLaTeX(n *node) string {
	return strings.TrimSpace(ommlChildren(n))
}

func ommlChildren(n *node) string {
	var b strings.Builder
	for _, c := range n.kids() {
		b.WriteString(ommlNode(c))
	}
	return b.String()
}

// arg renders a child element as one LaTeX group.
func ommlArg(n *node, name string) string { return ommlChildren(n.child(name)) }

func ommlNode(n *node) string {
	switch n.name {
	case "r":
		var b strings.Builder
		for _, t := range n.all("t") {
			b.WriteString(t.str())
		}
		return mathText(b.String(), n.path("rPr", "nor") != nil)
	case "f":
		num, den := ommlArg(n, "num"), ommlArg(n, "den")
		switch n.path("fPr", "type").attr("val") {
		case "lin":
			return num + "/" + den
		case "noBar":
			return `\genfrac{}{}{0pt}{}{` + num + "}{" + den + "}"
		}
		return `\frac{` + num + "}{" + den + "}"
	case "sSub":
		return group(ommlArg(n, "e")) + "_{" + ommlArg(n, "sub") + "}"
	case "sSup":
		return group(ommlArg(n, "e")) + "^{" + ommlArg(n, "sup") + "}"
	case "sSubSup":
		return group(ommlArg(n, "e")) + "_{" + ommlArg(n, "sub") + "}^{" + ommlArg(n, "sup") + "}"
	case "sPre":
		return "{}_{" + ommlArg(n, "sub") + "}^{" + ommlArg(n, "sup") + "}" + group(ommlArg(n, "e"))
	case "rad":
		e := ommlArg(n, "e")
		if deg := ommlArg(n, "deg"); deg != "" && n.path("radPr", "degHide").attr("val") != "1" {
			return `\sqrt[` + deg + "]{" + e + "}"
		}
		return `\sqrt{` + e + "}"
	case "nary":
		op := n.path("naryPr", "chr").attr("val")
		if op == "" {
			op = "∫" // OMML's default n-ary operator
		}
		s := naryOp(op)
		if sub := ommlArg(n, "sub"); sub != "" {
			s += "_{" + sub + "}"
		}
		if sup := ommlArg(n, "sup"); sup != "" {
			s += "^{" + sup + "}"
		}
		return s + " " + ommlArg(n, "e")
	case "d":
		pr := n.child("dPr")
		beg, end, sep := "(", ")", "|"
		if c := pr.child("begChr"); c != nil {
			beg = c.attr("val")
		}
		if c := pr.child("endChr"); c != nil {
			end = c.attr("val")
		}
		if c := pr.child("sepChr"); c != nil {
			sep = c.attr("val")
		}
		var parts []string
		for _, e := range n.kids() {
			if e.name == "e" {
				parts = append(parts, ommlChildren(e))
			}
		}
		return `\left` + delim(beg) + strings.Join(parts, mathText(sep, false)) + `\right` + delim(end)
	case "func":
		// A space only where the argument would run into the name: \sin x,
		// but \sin(x).
		fn, e := funcName(ommlArg(n, "fName")), ommlArg(n, "e")
		if r, _ := utf8.DecodeRuneInString(e); r < utf8.RuneSelf && (r|0x20 >= 'a' && r|0x20 <= 'z' || r >= '0' && r <= '9') {
			return fn + " " + e
		}
		return fn + e
	case "limLow":
		return group(ommlArg(n, "e")) + "_{" + ommlArg(n, "lim") + "}"
	case "limUpp":
		return group(ommlArg(n, "e")) + "^{" + ommlArg(n, "lim") + "}"
	case "acc":
		chr := n.path("accPr", "chr").attr("val")
		if chr == "" {
			chr = "̂" // OMML's default accent: circumflex
		}
		return accent(chr) + "{" + ommlArg(n, "e") + "}"
	case "bar":
		if n.path("barPr", "pos").attr("val") == "top" {
			return `\overline{` + ommlArg(n, "e") + "}"
		}
		return `\underline{` + ommlArg(n, "e") + "}"
	case "groupChr":
		pos := n.path("groupChrPr", "pos").attr("val")
		if pos == "top" {
			return `\overbrace{` + ommlArg(n, "e") + "}"
		}
		return `\underbrace{` + ommlArg(n, "e") + "}"
	case "box", "borderBox":
		return ommlArg(n, "e")
	case "m":
		var rows []string
		for _, mr := range n.kids() {
			if mr.name != "mr" {
				continue
			}
			var cells []string
			for _, e := range mr.kids() {
				if e.name == "e" {
					cells = append(cells, ommlChildren(e))
				}
			}
			rows = append(rows, strings.Join(cells, " & "))
		}
		return `\begin{matrix}` + strings.Join(rows, ` \\ `) + `\end{matrix}`
	case "eqArr":
		var rows []string
		for _, e := range n.kids() {
			if e.name == "e" {
				rows = append(rows, ommlChildren(e))
			}
		}
		return `\begin{aligned}` + strings.Join(rows, ` \\ `) + `\end{aligned}`
	case "e", "num", "den", "sub", "sup", "deg", "lim", "fName", "oMath":
		return ommlChildren(n)
	}
	// Properties (…Pr), and anything else: only their content counts.
	if strings.HasSuffix(n.name, "Pr") {
		return ""
	}
	return ommlChildren(n)
}

// group braces a multi-character base for a script.
func group(s string) string {
	if utf8.RuneCountInString(s) <= 1 || strings.HasPrefix(s, `\`) && !strings.ContainsAny(s[1:], ` {}\`) {
		return s
	}
	return "{" + s + "}"
}

var naryOps = map[string]string{
	"∑": `\sum`, "∏": `\prod`, "∐": `\coprod`, "∫": `\int`, "∬": `\iint`, "∭": `\iiint`,
	"∮": `\oint`, "⋃": `\bigcup`, "⋂": `\bigcap`, "⋁": `\bigvee`, "⋀": `\bigwedge`, "⨁": `\bigoplus`, "⨂": `\bigotimes`,
}

func naryOp(c string) string {
	if s, ok := naryOps[c]; ok {
		return s
	}
	return mathText(c, false)
}

func delim(c string) string {
	switch c {
	case "":
		return "."
	case "{":
		return `\{`
	case "}":
		return `\}`
	case "⟨", "〈":
		return `\langle`
	case "⟩", "〉":
		return `\rangle`
	case "‖":
		return `\|`
	case "⌊":
		return `\lfloor`
	case "⌋":
		return `\rfloor`
	case "⌈":
		return `\lceil`
	case "⌉":
		return `\rceil`
	}
	return c
}

var accents = map[string]string{
	"̂": `\hat`, "̃": `\tilde`, "̄": `\bar`, "̅": `\overline`, "̆": `\breve`,
	"̇": `\dot`, "̈": `\ddot`, "̌": `\check`, "̊": `\mathring`, "́": `\acute`,
	"̀": `\grave`, "⃗": `\vec`, "⃖": `\overleftarrow`, "⃡": `\overleftrightarrow`,
}

func accent(c string) string {
	if s, ok := accents[c]; ok {
		return s
	}
	return `\hat`
}

// knownFuncs are function names LaTeX has commands for.
var knownFuncs = map[string]bool{
	"sin": true, "cos": true, "tan": true, "cot": true, "sec": true, "csc": true, "arcsin": true, "arccos": true,
	"arctan": true, "sinh": true, "cosh": true, "tanh": true, "coth": true, "log": true, "ln": true, "lg": true,
	"exp": true, "lim": true, "max": true, "min": true, "sup": true, "inf": true, "det": true, "dim": true,
	"ker": true, "deg": true, "arg": true, "gcd": true, "Pr": true, "hom": true,
}

func funcName(name string) string {
	plain := strings.TrimSpace(name)
	if knownFuncs[plain] {
		return `\` + plain
	}
	if plain != "" && !strings.ContainsAny(plain, `\{}^_ `) {
		return `\operatorname{` + plain + "}"
	}
	return plain
}

// mathSymbols maps characters to LaTeX commands.
var mathSymbols = map[rune]string{
	'α': `\alpha`, 'β': `\beta`, 'γ': `\gamma`, 'δ': `\delta`, 'ε': `\epsilon`, 'ϵ': `\epsilon`, 'ζ': `\zeta`,
	'η': `\eta`, 'θ': `\theta`, 'ϑ': `\vartheta`, 'ι': `\iota`, 'κ': `\kappa`, 'λ': `\lambda`, 'μ': `\mu`,
	'ν': `\nu`, 'ξ': `\xi`, 'π': `\pi`, 'ϖ': `\varpi`, 'ρ': `\rho`, 'σ': `\sigma`, 'ς': `\varsigma`,
	'τ': `\tau`, 'υ': `\upsilon`, 'φ': `\phi`, 'ϕ': `\phi`, 'χ': `\chi`, 'ψ': `\psi`, 'ω': `\omega`,
	'Γ': `\Gamma`, 'Δ': `\Delta`, 'Θ': `\Theta`, 'Λ': `\Lambda`, 'Ξ': `\Xi`, 'Π': `\Pi`, 'Σ': `\Sigma`,
	'Υ': `\Upsilon`, 'Φ': `\Phi`, 'Ψ': `\Psi`, 'Ω': `\Omega`,
	'≤': `\le`, '≥': `\ge`, '≠': `\ne`, '≈': `\approx`, '≡': `\equiv`, '∼': `\sim`, '≅': `\cong`, '∝': `\propto`,
	'×': `\times`, '÷': `\div`, '·': `\cdot`, '⋅': `\cdot`, '±': `\pm`, '∓': `\mp`, '∘': `\circ`, '∗': `\ast`,
	'∞': `\infty`, '∂': `\partial`, '∇': `\nabla`, '∈': `\in`, '∉': `\notin`, '∋': `\ni`, '⊂': `\subset`,
	'⊃': `\supset`, '⊆': `\subseteq`, '⊇': `\supseteq`, '∪': `\cup`, '∩': `\cap`, '∅': `\emptyset`,
	'∀': `\forall`, '∃': `\exists`, '¬': `\neg`, '∧': `\wedge`, '∨': `\vee`, '→': `\to`, '←': `\leftarrow`,
	'↔': `\leftrightarrow`, '⇒': `\Rightarrow`, '⇐': `\Leftarrow`, '⇔': `\Leftrightarrow`, '↦': `\mapsto`,
	'…': `\ldots`, '⋯': `\cdots`, '⋮': `\vdots`, '⋱': `\ddots`, '′': `'`, '″': `''`, '°': `^\circ`,
	'ℏ': `\hbar`, 'ℓ': `\ell`, 'ℜ': `\Re`, 'ℑ': `\Im`, 'ℵ': `\aleph`, '⊕': `\oplus`, '⊗': `\otimes`,
	'⊥': `\perp`, '∥': `\parallel`, '∠': `\angle`, '√': `\surd`, '∑': `\sum`, '∏': `\prod`, '∫': `\int`,
	'{': `\{`, '}': `\}`, '%': `\%`, '#': `\#`, '&': `\&`, '$': `\$`, '_': `\_`,
	'−': `-`, ' ': ` `, ' ': ` `,
}

// mathText converts a run's text to LaTeX: symbols to commands, math
// italic letters (U+1D400…) to plain ones, and normal text (m:nor) to
// \text{}.
func mathText(s string, normal bool) string {
	if normal && strings.TrimSpace(s) != "" {
		return `\text{` + s + "}"
	}
	// Word writes a function name as text before an invisible "function
	// application" (U+2061); invisible times and separators follow it.
	s = strings.Map(func(r rune) rune {
		if r >= 0x2061 && r <= 0x2064 {
			return -1
		}
		return r
	}, s)
	if knownFuncs[s] {
		return `\` + s
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == 'ℎ': // math italic h, outside the block below
			r = 'h'
		case r >= 0x1D400 && r <= 0x1D6A3: // mathematical alphanumeric letters
			r = plainLetter(r)
		}
		if cmd, ok := mathSymbols[r]; ok {
			b.WriteString(cmd)
			// A command ending in a letter needs a space before what follows.
			if last := cmd[len(cmd)-1]; strings.HasPrefix(cmd, `\`) && (last|0x20 >= 'a' && last|0x20 <= 'z') {
				b.WriteByte(' ')
			}
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimRight(b.String(), " ")
}

// plainLetter maps a mathematical alphanumeric letter (bold, italic,
// script…, 52 letters per style) back to A–Z or a–z.
func plainLetter(r rune) rune {
	i := int(r-0x1D400) % 52
	if i < 26 {
		return rune('A' + i)
	}
	return rune('a' + i - 26)
}
