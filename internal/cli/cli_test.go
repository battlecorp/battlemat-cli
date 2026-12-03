package cli

import (
	"bytes"
	"strings"
	"testing"
)

func table() *Table {
	run := func() {}
	return &Table{
		Program: "bm", Summary: "A test.",
		Global: []Flag{{Name: "json", Kind: Bool}, {Name: "profile"}, {Name: "yes", Short: "y", Kind: Bool}},
		Commands: []*Command{
			{Path: []string{"mat", "token", "move"}, Summary: "Move a token", Handler: run,
				Args:  []Arg{{Name: "token"}, {Name: "to", Optional: true}},
				Flags: []Flag{{Name: "by"}, {Name: "all", Kind: Bool}, {Name: "mat", Short: "m"}}},
			{Path: []string{"mat", "wall", "add"}, Summary: "Add walls", Handler: run, Args: []Arg{{Name: "point", Variadic: true}}},
			{Path: []string{"roll"}, Summary: "Roll dice", Handler: run, Args: []Arg{{Name: "dice"}},
				Flags: []Flag{{Name: "count", Kind: Int}, {Name: "size", Enum: []string{"medium", "large"}}, {Name: "tag", Kind: List}}},
			{Path: []string{"roll", "list"}, Summary: "List rolls", Handler: run},
		},
	}
}

func TestParse(t *testing.T) {
	t.Run("words, arguments and flags anywhere", func(t *testing.T) {
		parsed, err := table().Parse([]string{"--profile", "work", "mat", "token", "move", "name:Goblin", "--by=-1,0", "-m", "abc", "--all", "--json"})
		if err != nil {
			t.Fatal(err)
		}
		inv := parsed.Invocation
		if inv == nil || inv.Command.Name() != "mat token move" {
			t.Fatalf("parsed %v", parsed.Path)
		}
		if inv.Arg("token") != "name:Goblin" || inv.Arg("to") != "" || inv.String("by") != "-1,0" || inv.String("mat") != "abc" || !inv.Bool("all") {
			t.Errorf("arguments and flags were read wrongly: %+v", inv)
		}
		if parsed.Global.String("profile") != "work" || !parsed.Global.Bool("json") || parsed.Global.Bool("yes") {
			t.Errorf("the flags every command takes were read wrongly")
		}
	})
	t.Run("a coordinate that starts with a minus is an argument", func(t *testing.T) {
		parsed, err := table().Parse([]string{"mat", "token", "move", "t1", "-2,3"})
		if err != nil || parsed.Invocation.Arg("to") != "-2,3" {
			t.Errorf("got %v, %v", parsed.Invocation, err)
		}
	})
	t.Run("a command with others under it", func(t *testing.T) {
		parsed, _ := table().Parse([]string{"roll", "2d6+3"})
		if parsed.Invocation == nil || parsed.Invocation.Command.Name() != "roll" || parsed.Invocation.Arg("dice") != "2d6+3" {
			t.Errorf("roll 2d6+3 parsed as %v", parsed.Path)
		}
		parsed, _ = table().Parse([]string{"roll", "list"})
		if parsed.Invocation == nil || parsed.Invocation.Command.Name() != "roll list" {
			t.Errorf("roll list parsed as %v", parsed.Path)
		}
	})
	t.Run("a command's own flag ends its words", func(t *testing.T) {
		// "list" after a flag of roll's is an argument of roll, not the
		// command "roll list", which has no such flag.
		parsed, err := table().Parse([]string{"roll", "--count", "2", "list"})
		if err != nil || parsed.Invocation.Command.Name() != "roll" || parsed.Invocation.Arg("dice") != "list" {
			t.Errorf("got %v, %v", parsed.Path, err)
		}
		// A flag every command takes does not.
		parsed, err = table().Parse([]string{"roll", "--json", "list"})
		if err != nil || parsed.Invocation.Command.Name() != "roll list" {
			t.Errorf("got %v, %v", parsed.Path, err)
		}
	})
	t.Run("every remaining word, and --", func(t *testing.T) {
		parsed, err := table().Parse([]string{"mat", "wall", "add", "1,1", "--", "--odd", "2,2"})
		if err != nil || strings.Join(parsed.Invocation.ArgList("point"), " ") != "1,1 --odd 2,2" {
			t.Errorf("got %v, %v", parsed.Invocation.ArgList("point"), err)
		}
	})
	t.Run("typed and repeated flags", func(t *testing.T) {
		parsed, err := table().Parse([]string{"roll", "d20", "--count", "3", "--tag", "a,b", "--tag", "c", "--size", "large"})
		if err != nil {
			t.Fatal(err)
		}
		inv := parsed.Invocation
		if inv.Int("count") != 3 || strings.Join(inv.List("tag"), "|") != "a|b|c" || len(inv.RawList("tag")) != 2 || inv.String("size") != "large" {
			t.Errorf("flags were read wrongly")
		}
	})
	t.Run("help", func(t *testing.T) {
		for _, argv := range [][]string{{}, {"mat"}, {"mat", "token", "move", "--help"}, {"-h"}, {"mat", "token"}} {
			parsed, err := table().Parse(argv)
			if err != nil || !parsed.Help {
				t.Errorf("%v: help=%v err=%v", argv, parsed.Help, err)
			}
		}
	})
	for name, argv := range map[string][]string{
		"an unknown command":         {"mta", "token"},
		"an unknown flag":            {"roll", "d20", "--cuont", "2"},
		"a missing argument":         {"mat", "token", "move"},
		"an argument too many":       {"roll", "d20", "d6"},
		"a flag without its value":   {"roll", "d20", "--count"},
		"a number that is not one":   {"roll", "d20", "--count", "many"},
		"a value not of the choices": {"roll", "d20", "--size", "huge"},
		"a boolean that is not one":  {"mat", "token", "move", "t", "--all=maybe"},
	} {
		if _, err := table().Parse(argv); err == nil {
			t.Errorf("%s was accepted: %v", name, argv)
		} else if _, ok := err.(*UsageError); !ok {
			t.Errorf("%s: the error is not a usage error: %v", name, err)
		}
	}
	if _, err := table().Parse([]string{"mat", "tokn"}); err == nil || !strings.Contains(err.Error(), `did you mean "token"`) {
		t.Errorf("no suggestion for a near miss: %v", err)
	}
}

func TestHelpCatalogAndCompletion(t *testing.T) {
	tb := table()
	var out bytes.Buffer
	tb.WriteHelp(&out, nil)
	for _, want := range []string{"Usage: bm <command>", "mat", "Roll dice", "--profile"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the top help lacks %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	tb.WriteHelp(&out, []string{"mat", "token", "move"})
	for _, want := range []string{"Usage: bm mat token move <token> [<to>] [flags]", "--by", "-m, --mat"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("a command's help lacks %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	tb.WriteHelp(&out, []string{"roll"})
	if !strings.Contains(out.String(), "Usage: bm roll <dice>") || !strings.Contains(out.String(), "list") {
		t.Errorf("a command with others under it does not show both:\n%s", out.String())
	}

	catalog := tb.Catalog()
	if len(catalog) != 4 || catalog[0].Command != "mat token move" || len(catalog[0].Args) != 2 || catalog[2].Flags[0].Type != "integer" {
		t.Errorf("the catalog is wrong: %+v", catalog)
	}

	for words, want := range map[string]string{
		"":                 "mat roll",
		"m":                "mat",
		"mat ":             "token wall",
		"mat token move -": "--all --by --json --mat --profile --yes",
		"roll --size ":     "large medium",
		"roll --size l":    "large",
		"roll l":           "list",
	} {
		got := strings.Join(tb.Complete(strings.Split(words, " ")), " ")
		if got != want {
			t.Errorf("completing %q gives %q, want %q", words, got, want)
		}
	}
	for _, shell := range []string{"bash", "zsh", "fish"} {
		if script, err := CompletionScript(shell, "bm"); err != nil || !strings.Contains(script, "bm __complete") {
			t.Errorf("%s: %v", shell, err)
		}
	}
	if _, err := CompletionScript("tcsh", "bm"); err == nil {
		t.Error("a shell without completion was accepted")
	}
}
