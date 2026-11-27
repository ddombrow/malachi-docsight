package convert

import (
	"math"
	"regexp"
	"strings"
	"unicode/utf8"
)

// A spreadsheet number format says how Excel shows a value: as a date, a
// percentage, an amount of money. docsight keeps the value as stored (to
// 15 significant digits) but shows what kind of number it is, so 0.15 in
// a percent format is 15%, and 1234.5 in a dollar format is $1234.5: the
// model need not guess from the column's header.
type numFmt struct {
	date     bool
	percent  bool
	currency string // its symbol
	suffix   bool   // the symbol follows the number
}

// builtinNumFmt is a format Excel predefines, by id. Ids 5-8 and 41-44
// (currency and accounting) depend on the locale, so files spell them out.
func builtinNumFmt(id int) numFmt {
	return numFmt{date: builtinDateFormats[id], percent: id == 9 || id == 10}
}

var (
	// Padding (_x) and repetition (*x) take the next character as their
	// argument, which prints as space or fill, never as itself.
	fmtPadding = regexp.MustCompile(`[_*].`)
	// [$€-407]: a currency symbol and locale; [$-409] is a locale alone.
	fmtLocaleCurrency = regexp.MustCompile(`\[\$([^\]-]+)[^\]]*\]`)
	fmtBracket        = regexp.MustCompile(`\[[^\]]*\]`)
	currencySymbols   = "$£€¥₹₩₽₺₪฿₫₱₴₦"
)

// parseNumFmt reads a format code such as `#,##0.00 [$€-407]`. Only its
// first section, for positive numbers, is read: the others vary the sign.
func parseNumFmt(code string) numFmt {
	nf := numFmt{date: isDateFormat(code)}
	if nf.date {
		return nf
	}
	section := firstSection(code)
	section = fmtPadding.ReplaceAllString(section, " ")
	digit := strings.IndexAny(section, "0#?")
	at := -1
	if m := fmtLocaleCurrency.FindStringSubmatchIndex(section); m != nil {
		nf.currency, at = section[m[2]:m[3]], m[0]
	}
	// Outside brackets, a currency sign prints as itself, quoted or not.
	plain := fmtBracket.ReplaceAllStringFunc(section, func(s string) string { return strings.Repeat(" ", len(s)) })
	if nf.currency == "" {
		if i := strings.IndexAny(plain, currencySymbols); i >= 0 {
			_, n := utf8.DecodeRuneInString(plain[i:])
			nf.currency, at = plain[i:i+n], i
		}
	}
	nf.suffix = nf.currency != "" && digit >= 0 && at > digit
	unquoted := literalInFormat.ReplaceAllString(section, "")
	nf.percent = strings.Contains(unquoted, "%")
	return nf
}

// firstSection is a format code up to its first unquoted semicolon.
func firstSection(code string) string {
	quoted := false
	for i := 0; i < len(code); i++ {
		switch code[i] {
		case '"':
			quoted = !quoted
		case '\\':
			i++
		case ';':
			if !quoted {
				return code[:i]
			}
		}
	}
	return code
}

// format shows a number in its format.
func (nf numFmt) format(f float64, date1904 bool) string {
	switch {
	case nf.date:
		return excelDate(f, date1904)
	case nf.percent:
		return number(f*100) + "%"
	case nf.currency != "":
		sign := ""
		if f < 0 {
			sign = "-"
		}
		if nf.suffix {
			return sign + number(math.Abs(f)) + " " + nf.currency
		}
		if utf8.RuneCountInString(nf.currency) > 1 { // a code, like USD
			return sign + nf.currency + " " + number(math.Abs(f))
		}
		return sign + nf.currency + number(math.Abs(f))
	}
	return number(f)
}
