package cli

import (
	"flag"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/AbrahamCete/dir3-cli/internal/dir3"
	"github.com/AbrahamCete/dir3-cli/internal/safe"
)

func parseStrictBase10Int(raw, flagName string) (int, error) {
	if safe.HasInvalidInput(raw) {
		return 0, &dir3.ValidationError{Message: fmt.Sprintf("invalid --%s: contains invalid UTF-8, control, or BiDi characters", flagName)}
	}
	if raw == "" {
		return 0, &dir3.ValidationError{Message: fmt.Sprintf("--%s must not be empty", flagName)}
	}
	start := 0
	if raw[0] == '-' {
		start = 1
		if len(raw) == 1 {
			return 0, &dir3.ValidationError{Message: fmt.Sprintf("invalid --%s: expected base-10 integer", flagName)}
		}
	}
	digits := raw[start:]
	if len(digits) > 1 && digits[0] == '0' {
		return 0, &dir3.ValidationError{Message: fmt.Sprintf("invalid --%s: leading zeros are not allowed (base-10 integer expected)", flagName)}
	}
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return 0, &dir3.ValidationError{Message: fmt.Sprintf("invalid --%s: expected base-10 integer", flagName)}
		}
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return 0, &dir3.ValidationError{Message: fmt.Sprintf("invalid --%s: integer out of range", flagName)}
	}
	return v, nil
}

// EffectiveHumanFlag mirrors Go's bool flag parsing (strconv.ParseBool, respecting "--").
func EffectiveHumanFlag(args []string) bool {
	human := false
	for _, tok := range args {
		if tok == "--" {
			break
		}
		if tok == "--human" || tok == "-human" {
			human = true
			continue
		}
		if strings.HasPrefix(tok, "--human=") || strings.HasPrefix(tok, "-human=") {
			idx := strings.IndexByte(tok, '=')
			if v, err := strconv.ParseBool(tok[idx+1:]); err == nil {
				human = v
			}
		}
	}
	return human
}

func canonicalFlagName(tok string) string {
	return "--" + strings.TrimLeft(tok, "-")
}

func validateFlagValue(canon, val string) error {
	if !utf8.ValidString(val) {
		return &dir3.ValidationError{Message: fmt.Sprintf("%s contains invalid UTF-8", canon)}
	}
	if safe.HasInvalidInput(val) {
		return &dir3.ValidationError{Message: fmt.Sprintf("%s contains control or BiDi characters", canon)}
	}
	if safe.IsEffectivelyEmpty(val) {
		return &dir3.ValidationError{Message: fmt.Sprintf("%s must not be empty", canon)}
	}
	return nil
}

func parseFlags(fs *flag.FlagSet, args []string, boolFlags, valFlags map[string]bool) ([]string, error) {
	var flagArgs []string
	var posArgs []string
	seenFlags := map[string]bool{}

	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "--" {
			posArgs = append(posArgs, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(tok, "-") || tok == "-" {
			posArgs = append(posArgs, tok)
			continue
		}
		if tok == "-h" || tok == "--help" {
			return nil, &dir3.ValidationError{Message: fmt.Sprintf("run 'dir3 help %s' for command usage", fs.Name())}
		}
		if eq := strings.IndexByte(tok, '='); eq >= 0 {
			name := tok[:eq]
			val := tok[eq+1:]
			canon := canonicalFlagName(name)
			if valFlags[name] {
				if seenFlags[canon] {
					return nil, &dir3.ValidationError{Message: fmt.Sprintf("duplicate flag %s", canon)}
				}
				seenFlags[canon] = true
				if err := validateFlagValue(canon, val); err != nil {
					return nil, err
				}
				flagArgs = append(flagArgs, tok)
				continue
			}
			if boolFlags[name] {
				if seenFlags[canon] {
					return nil, &dir3.ValidationError{Message: fmt.Sprintf("duplicate flag %s", canon)}
				}
				seenFlags[canon] = true
				if _, err := strconv.ParseBool(val); err != nil {
					return nil, &dir3.ValidationError{Message: fmt.Sprintf("invalid boolean value for %s", canon)}
				}
				flagArgs = append(flagArgs, tok)
				continue
			}
			return nil, &dir3.ValidationError{Message: fmt.Sprintf("unknown flag %s", safe.QuoteInput(name))}
		}
		if boolFlags[tok] {
			canon := canonicalFlagName(tok)
			if seenFlags[canon] {
				return nil, &dir3.ValidationError{Message: fmt.Sprintf("duplicate flag %s", canon)}
			}
			seenFlags[canon] = true
			flagArgs = append(flagArgs, tok)
			continue
		}
		if valFlags[tok] {
			canon := canonicalFlagName(tok)
			if seenFlags[canon] {
				return nil, &dir3.ValidationError{Message: fmt.Sprintf("duplicate flag %s", canon)}
			}
			seenFlags[canon] = true
			if i+1 >= len(args) {
				return nil, &dir3.ValidationError{Message: fmt.Sprintf("flag %s requires a value", tok)}
			}
			next := args[i+1]
			if next == "--" || (strings.HasPrefix(next, "-") && next != "-") {
				return nil, &dir3.ValidationError{Message: fmt.Sprintf("flag %s requires a value (use %s=<value> for a literal leading dash)", tok, tok)}
			}
			if err := validateFlagValue(canon, next); err != nil {
				return nil, err
			}
			flagArgs = append(flagArgs, tok, next)
			i++
			continue
		}
		return nil, &dir3.ValidationError{Message: fmt.Sprintf("unknown flag %s", safe.QuoteInput(tok))}
	}

	if err := fs.Parse(flagArgs); err != nil {
		return nil, &dir3.ValidationError{Message: err.Error()}
	}
	posArgs = append(posArgs, fs.Args()...)
	return posArgs, nil
}
