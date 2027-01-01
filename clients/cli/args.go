package main

import (
	"flag"
	"fmt"
	"strings"
)

// parseArgs reads a verb's arguments. Flags may come before, between or after
// the positional arguments; everything after "--" is positional. It returns the
// positionals, and refuses fewer than minimum, more than maximum, and a flag
// given twice, so no argument is dropped without a word. It also refuses an
// empty -workspace or -slug. Call it before any request.
func parseArgs(fs *flag.FlagSet, args []string, minimum, maximum int, usage string) ([]string, error) {
	var flags, positionals []string
	seen := map[string]bool{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positionals = append(positionals, args[i+1:]...)
			break
		}
		if len(arg) < 2 || arg[0] != '-' {
			positionals = append(positionals, arg)
			continue
		}
		flags = append(flags, arg)
		name, _, hasValue := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-"), "=")
		f := fs.Lookup(name)
		if f == nil {
			continue // fs.Parse refuses it
		}
		if seen[name] {
			return nil, fmt.Errorf("-%s is given more than once", name)
		}
		seen[name] = true
		if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
			continue
		}
		if !hasValue && i+1 < len(args) {
			i++
			flags = append(flags, args[i])
		}
	}
	if err := fs.Parse(flags); err != nil {
		return nil, err
	}
	// An empty -workspace or -slug, such as from an unset shell variable, would
	// otherwise act on the caller's own workspace.
	for _, name := range []string{"workspace", "slug"} {
		if seen[name] && fs.Lookup(name).Value.String() == "" {
			return nil, fmt.Errorf("-%s is empty (leave the flag out to use the default)", name)
		}
	}
	if len(positionals) > maximum {
		return nil, fmt.Errorf("unexpected argument %q (quote a value of more than one word)", positionals[maximum])
	}
	if len(positionals) < minimum {
		return nil, fmt.Errorf("%s", usage)
	}
	return positionals, nil
}

// plainArgs is parseArgs for a verb that has no flags.
func plainArgs(verb string, args []string, minimum, maximum int, usage string) ([]string, error) {
	fs := flag.NewFlagSet(verb, flag.ContinueOnError)
	return parseArgs(fs, args, minimum, maximum, usage)
}

// noArgs refuses any argument, for a verb that takes none.
func noArgs(verb string, args []string) error {
	_, err := plainArgs(verb, args, 0, 0, "usage: collective "+verb)
	return err
}
