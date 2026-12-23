package main

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// This file contains the OCR gold-count clean-up that sits in front of the
// legacy quantity parser. Background: at 640x360 the gold counter is only
// 47x15 px and PP-OCRv5 sometimes reads the trailing "8" as "B", producing
// "14237B" for the true value 142378. The old extractor used a digits-only
// regex and silently recorded 14237, i.e. a plausible but five-digit-wrong
// number. We now normalise a token that is almost entirely numeric, then
// validate it strictly, and reject anything ambiguous instead of truncating it.

// ocrDigitLookalikes maps the letters PP-OCR most often produces in place of a
// digit to that digit. Keys are upper-case; input is upper-cased first so
// "b", "o", "l", ... behave like their upper-case forms. The list is
// deliberately small: only visually unambiguous digit lookalikes. Mapping is
// applied only when the whole token is overwhelmingly numeric (see
// normalizeOCRQuantity), never to arbitrary text.
var ocrDigitLookalikes = map[rune]byte{
	'B': '8',
	'O': '0',
	'I': '1',
	'L': '1',
	'S': '5',
	'G': '6',
	'Z': '2',
	'A': '4',
}

// ocrEdgeDecorations are characters that may wrap a counter when the crop
// catches a label or punctuation, e.g. "：142378", "142378。", "[142378]".
// Only leading/trailing characters are removed. Internal separators are NOT
// stripped: legacy inputs such as "1,234" (-> 234) keep their historical
// contract, and a token with separators in the middle is rejected by the
// strict parser and falls back to the legacy extractor.
const ocrEdgeDecorations = " \t\r\n\v\f\u00a0\u3000\"'`“”‘’()[]{}<>（）【】《》:：;；,，、。.·|"

// maxOCRQuantityDigits is a sanity bound: a gold-bar count is at most a few
// million; a "number" longer than this is OCR noise, not a quantity.
const maxOCRQuantityDigits = 12

func isASCIILetter(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

func trimOCRDecorations(s string) string {
	return strings.Trim(s, ocrEdgeDecorations)
}

// normalizeOCRQuantity is the strict OCR normaliser for a bare gold-count
// token. It accepts only:
//
//   - ASCII digits, optionally wrapped in whitespace/punctuation;
//   - ASCII letters from ocrDigitLookalikes, mapped to digits, but only when
//     the token is overwhelmingly numeric (digits >= 2 * letters), e.g.
//     "14237B" -> "142378", "l42378" -> "142378".
//
// Empty strings, Chinese text, unsupported characters (X, C, ...), tokens
// made mostly of letters ("AB12", "1O", "B") and absurdly long digit runs are
// rejected. The returned normalised text is the decimal form that was parsed.
func normalizeOCRQuantity(raw string) (normalized string, quantity int64, ok bool) {
	trimmed := trimOCRDecorations(raw)
	if trimmed == "" {
		return "", 0, false
	}
	digits := make([]byte, 0, len(trimmed))
	digitCount, letterCount := 0, 0
	for _, r := range trimmed {
		switch {
		case r >= '0' && r <= '9':
			digits = append(digits, byte(r))
			digitCount++
		case isASCIILetter(r):
			d, known := ocrDigitLookalikes[unicode.ToUpper(r)]
			if !known {
				return "", 0, false
			}
			digits = append(digits, d)
			letterCount++
		default:
			// Chinese characters, punctuation, separators, full-width digits,
			// emoji, ... are not part of a bare counter token.
			return "", 0, false
		}
	}
	if digitCount == 0 {
		return "", 0, false
	}
	// "Almost all digits": at least twice as many digits as lookalike letters.
	// "14237B" (5:1) and "l42378" (5:1) pass; "1O", "AB12", "B" do not.
	if letterCount > 0 && digitCount < 2*letterCount {
		return "", 0, false
	}
	if len(digits) > maxOCRQuantityDigits {
		return "", 0, false
	}
	normalized = string(digits)
	q, err := strconv.ParseInt(normalized, 10, 64)
	if err != nil {
		return "", 0, false
	}
	return normalized, q, true
}

// sanitizeOCRQuantity is the numeric form of normalizeOCRQuantity.
func sanitizeOCRQuantity(raw string) (int64, bool) {
	_, q, ok := normalizeOCRQuantity(raw)
	return q, ok
}

// mixesASCIILettersAndDigits reports whether text contains at least one ASCII
// letter and at least one ASCII digit. If such a token did not pass
// normalizeOCRQuantity it is an ambiguous OCR reading (e.g. "14237X",
// "1O", "abc123"); running the legacy digits-only extractor on it would
// silently return the first/longest digit run and record a wrong quantity, so
// extractQuantity rejects it instead.
func mixesASCIILettersAndDigits(text string) bool {
	hasLetter, hasDigit := false, false
	for _, r := range text {
		if r >= '0' && r <= '9' {
			hasDigit = true
		} else if isASCIILetter(r) {
			hasLetter = true
		}
		if hasLetter && hasDigit {
			return true
		}
	}
	return false
}

// floatValue extracts a float64 from a JSON-decoded number (json.Number when
// the decoder uses UseNumber, as upload.go does) or a plain float64/int. It
// is used only for logging the OCR confidence; missing or malformed values
// are reported as unknown rather than failing the upload.
func floatValue(v any) (float64, bool) {
	switch x := v.(type) {
	case nil:
		return 0, false
	case json.Number:
		f, err := x.Float64()
		if err != nil {
			return 0, false
		}
		return f, true
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err != nil {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

// formatConfidence renders an OCR confidence for the log ("0.953" or "未知").
func formatConfidence(confidence float64, ok bool) string {
	if !ok {
		return "未知"
	}
	return fmt.Sprintf("%.3f", confidence)
}
