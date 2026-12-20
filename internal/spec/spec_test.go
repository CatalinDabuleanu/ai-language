package spec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const goodMain = "# shop\n\nSells things.\n\n## Type\n\ncli\n"

func load(t *testing.T, files map[string]string) (*Project, string) {
	t.Helper()
	dir := t.TempDir()
	for path, text := range files {
		path = filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p, problems, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, problem := range problems {
		lines = append(lines, problem.String())
	}
	return p, strings.Join(lines, "\n")
}

func TestLoad(t *testing.T) {
	p, problems := load(t, map[string]string{
		"main.md": "# shop\r\n\r\nSells things.\r\n\r\n## Type\r\n\r\n`CLI`\r\n\r\n## Rules\r\n\r\n- Be nice.\r\n",
		"features/pay/pay.md": "# Pay\n\nTakes money.\n\n## Behaviour\n\nPays.\n\n```\n## not a heading\n```\n\n" +
			"## Depends on\n\n- user-login\n* `cart`: to know the price\n\n" +
			"## Examples\n\n### Paying:\n\n```cli\n$ shop pay\nPaid\n```\n",
		"features/cart/cart.md":             "# Cart\n\n## Purpose\n\nHolds things.\n\n## Behavior\n\nHolds.\n\n## Depends on\n\n- user-login\n",
		"features/user-login/user-login.md": "# Login\n\n## Behavior\n\nLogs in.\n",
	})
	if strings.Contains(problems, "error") {
		t.Fatal(problems)
	}
	if n := strings.Count(problems, "no examples"); n != 2 {
		t.Errorf("want 2 warnings about examples, got:\n%s", problems)
	}
	var order []string
	for _, f := range p.Features {
		order = append(order, f.Name)
	}
	if got := strings.Join(order, " "); got != "user-login cart pay" {
		t.Errorf("order: %s", got)
	}
	if p.Name != "shop" || p.Type != CLI || p.Purpose != "Sells things." || p.Rules != "- Be nice." {
		t.Errorf("project: %+v", p)
	}
	pay := p.Feature("pay")
	if !strings.Contains(pay.Behavior, "## not a heading") {
		t.Errorf("behavior was cut at a heading inside a code block: %q", pay.Behavior)
	}
	if len(pay.Examples) != 1 || pay.Examples[0].Title != "Paying" || pay.Examples[0].Steps[0].Line != 23 {
		t.Errorf("examples: %+v", pay.Examples)
	}
	login := p.Feature("user-login")
	if login.Package() != "userlogin" || login.Field() != "UserLogin" {
		t.Errorf("names: %s %s", login.Package(), login.Field())
	}
	if got := len(p.Closure("cart")); got != 2 {
		t.Errorf("cart needs %d features, want 2", got)
	}
}

func TestProblems(t *testing.T) {
	const feature = "# F\n\n## Behavior\n\nDoes it.\n"
	for name, test := range map[string]struct {
		files map[string]string
		want  string
	}{
		"no features":       {map[string]string{"main.md": goodMain}, "there are no features yet"},
		"no type":           {map[string]string{"main.md": "# shop\n\nSells.\n"}, "add a `## Type` section"},
		"wrong type":        {map[string]string{"main.md": "# shop\n\nSells.\n\n## Type\n\nweb\n"}, "main.md:5: error: the type must be `cli` or `api` (got \"web\")"},
		"bad name":          {map[string]string{"main.md": "# My Shop\n\nSells.\n\n## Type\n\ncli\n"}, "main.md:1: error: the title is the program's name"},
		"no purpose":        {map[string]string{"main.md": "# shop\n\n## Type\n\ncli\n"}, "say what the project is for"},
		"unknown section":   {map[string]string{"main.md": goodMain + "\n## Colors\n"}, `main.md:9: error: unknown section "Colors"`},
		"section twice":     {map[string]string{"main.md": goodMain + "\n## Type\n"}, "appears twice"},
		"no spec":           {map[string]string{"main.md": goodMain, "features/a/b.md": feature}, "features/a: error: this feature has no a.md file"},
		"extra file":        {map[string]string{"main.md": goodMain, "features/a/a.md": feature, "features/a/b.md": ""}, "features/a/b.md: warning: ignored"},
		"no behavior":       {map[string]string{"main.md": goodMain, "features/a/a.md": "# A\n"}, "describe what the feature does"},
		"bad folder":        {map[string]string{"main.md": goodMain, "features/A_b/A_b.md": feature}, "folder name can only have"},
		"reserved folder":   {map[string]string{"main.md": goodMain, "features/type/type.md": feature}, "reserved word"},
		"similar folders":   {map[string]string{"main.md": goodMain, "features/a-b/a-b.md": feature, "features/ab/ab.md": feature}, "too similar"},
		"unknown dep":       {map[string]string{"main.md": goodMain, "features/a/a.md": feature + "\n## Depends on\n\n- b\n"}, `depends on "b", but there is no features/b folder`},
		"prose dep":         {map[string]string{"main.md": goodMain, "features/a/a.md": feature + "\n## Depends on\n\nthe b feature\n"}, "features/a/a.md:9: error: list one feature per line"},
		"circle":            {map[string]string{"main.md": goodMain, "features/a/a.md": feature + "\n## Depends on\n\n- b\n", "features/b/b.md": feature + "\n## Depends on\n\n- a\n"}, "in a circle: a -> b -> a"},
		"itself":            {map[string]string{"main.md": goodMain, "features/a/a.md": feature + "\n## Depends on\n\n- a\n"}, "cannot depend on itself"},
		"wrong example":     {map[string]string{"main.md": goodMain, "features/a/a.md": feature + "\n## Examples\n\n```http\n> GET /\n< 200\n```\n"}, "features/a/a.md:9: error: examples in this type of project are ```cli blocks"},
		"unclosed example":  {map[string]string{"main.md": goodMain, "features/a/a.md": feature + "\n## Examples\n\n```cli\n$ shop\n"}, "features/a/a.md:9: error: this code block is never closed"},
		"example elsewhere": {map[string]string{"main.md": goodMain, "features/a/a.md": feature + "\n## Examples\n\n```cli\n$ shop a\n$ other a\n```\n"}, "features/a/a.md:11: error: commands must start with `shop`"},
	} {
		t.Run(name, func(t *testing.T) {
			_, problems := load(t, test.files)
			if !strings.Contains(problems, test.want) {
				t.Errorf("want %q, got:\n%s", test.want, problems)
			}
		})
	}
}

func TestNoMain(t *testing.T) {
	if _, _, err := Load(t.TempDir()); err == nil || !strings.Contains(err.Error(), "has no main.md") {
		t.Errorf("got %v", err)
	}
}
