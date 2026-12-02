package app

import (
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"

	"github.com/battlecorp/battlemat-cli/internal/fail"
)

// diceTerm is some dice of one kind: 2d6, or -1d4.
type diceTerm struct {
	count, sides int
	negative     bool
}

// parseDice reads dice notation: terms of dice and whole numbers joined by
// + and -, such as "2d6+1d4+3", "d20" and "1d20-1".
func parseDice(expression string) (terms []diceTerm, modifier int, err error) {
	compact := strings.ToLower(strings.Join(strings.Fields(expression), ""))
	if compact == "" {
		return nil, 0, fail.Usagef("no dice were given: write them like 2d6+3")
	}
	bad := func() ([]diceTerm, int, error) {
		return nil, 0, fail.Usagef("%q is not dice notation: write it like 2d6+3", expression)
	}
	rest := compact
	for rest != "" {
		negative := false
		switch rest[0] {
		case '+':
			rest = rest[1:]
		case '-':
			negative, rest = true, rest[1:]
		default:
			if len(rest) != len(compact) {
				return bad()
			}
		}
		end := strings.IndexAny(rest, "+-")
		if end < 0 {
			end = len(rest)
		}
		part := rest[:end]
		rest = rest[end:]
		if part == "" {
			return bad()
		}
		countText, sidesText, isDice := strings.Cut(part, "d")
		if !isDice {
			n, err := strconv.Atoi(part)
			if err != nil || n > 100000 {
				return bad()
			}
			if negative {
				n = -n
			}
			modifier += n
			continue
		}
		count := 1
		if countText != "" {
			if count, err = strconv.Atoi(countText); err != nil {
				return bad()
			}
		}
		sides, err := strconv.Atoi(sidesText)
		if err != nil {
			return bad()
		}
		if count < 1 || count > 100 || sides < 2 || sides > 1000 {
			return nil, 0, fail.Usagef("%q: 1 to 100 dice of 2 to 1000 sides can be rolled", part)
		}
		terms = append(terms, diceTerm{count: count, sides: sides, negative: negative})
	}
	if len(terms) == 0 {
		return nil, 0, fail.Usagef("%q has no dice in it: write them like 2d6+3", expression)
	}
	return terms, modifier, nil
}

// formatDice writes dice as they are conventionally written.
func formatDice(terms []diceTerm, modifier int) string {
	var b strings.Builder
	for i, term := range terms {
		switch {
		case term.negative:
			b.WriteString("-")
		case i > 0:
			b.WriteString("+")
		}
		fmt.Fprintf(&b, "%dd%d", term.count, term.sides)
	}
	if modifier != 0 {
		fmt.Fprintf(&b, "%+d", modifier)
	}
	return b.String()
}

// rollDice rolls the dice: the total, and what each die showed, term by
// term.
func (a *App) rollDice(terms []diceTerm, modifier int) (total int, dice [][]int) {
	roll := a.Roll
	if roll == nil {
		roll = func(sides int) int { return rand.IntN(sides) + 1 }
	}
	total = modifier
	for _, term := range terms {
		shown := make([]int, term.count)
		for i := range shown {
			shown[i] = roll(term.sides)
			if term.negative {
				total -= shown[i]
			} else {
				total += shown[i]
			}
		}
		dice = append(dice, shown)
	}
	return total, dice
}
