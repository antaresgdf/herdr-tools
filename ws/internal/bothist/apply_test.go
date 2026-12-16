package bothist

import (
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"herdr-tools/ws/internal/testutil"
)

func TestUndoMixed(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	f.write("MEMORY.md", "keep\nbefore\n")
	f.write("memory/lost", "lost")
	f.write("SOUL.md", "original\n")
	f.write(skill, "header\nold\ntail\n")
	first := f.record("owner")
	if _, err := Undo(ctx, f.Paths, first); err == nil {
		t.Fatal("undid the first record")
	}
	f.write("MEMORY.md", "keep\nafter\n")
	f.remove("memory/lost")
	f.write("memory/new", "added\n")
	f.write("SOUL.md", "changed\n")
	f.write(skill, "header\nnew\ntail\n")
	target := f.record("bot")
	f.write("MEMORY.md", "fresh\nkeep\nafter\n")
	t.Chdir(f.Home)
	id, err := Undo(ctx, f.Paths, target)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"MEMORY.md": "fresh\nkeep\nbefore\n", "memory/lost": "lost", "SOUL.md": "original\n", skill: "header\nold\ntail\n"}
	if got := f.files(); !maps.Equal(got, want) {
		t.Fatalf("home: %q", got)
	}
	if data, err := os.ReadFile("MEMORY.md"); err != nil || string(data) != want["MEMORY.md"] {
		t.Fatalf("chat cwd: %q, %v", data, err)
	}
	log := f.list(0)
	if len(log) != 4 || log[0].ID != id || log[0].Author != "undo" || log[0].Undo != target || log[0].CanUndo ||
		log[1].Author != "owner" || !log[1].CanUndo || log[2].CanUndo || log[2].UndoneAt != log[0].Time || log[3].CanUndo {
		t.Fatalf("history: %+v", log)
	}
	f.checkDiff(log[1].ID, "MEMORY.md", "M", "+fresh")
	f.checkDiff(id, "MEMORY.md", "M", "+before")
	f.checkDiff(id, "memory/lost", "A", "+lost")
	f.checkDiff(id, "memory/new", "D", "-added")
	for _, blocked := range []string{target, id} {
		if _, err := Undo(ctx, f.Paths, blocked); err == nil || !maps.Equal(f.files(), want) || len(f.list(0)) != 4 {
			t.Errorf("undo %s: %v", blocked, err)
		}
	}
}

func TestUndoMarkdown(t *testing.T) {
	const paragraphs = "# Notes\n\nFirst\n\nSecond\n"
	const block = "\n```\nexample\n```\n"
	for _, tc := range []struct{ name, path, before, after, prefix string }{
		{"created skill", skill, "", paragraphs + block, ""},
		{"edited soul", "SOUL.md", paragraphs + block + block, paragraphs + block, ""},
		{"fresh memory", "MEMORY.md", paragraphs + " \t\nold\n \t\n", paragraphs + " \t\nnew\n\n", "fresh\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			f.write("memory/keep", "keep\n")
			if tc.before != "" {
				f.write(tc.path, tc.before)
			}
			f.record("owner")
			want := f.files()
			f.write(tc.path, tc.after)
			target := f.record("bot")
			if tc.prefix != "" {
				f.write(tc.path, tc.prefix+tc.after)
				want[tc.path] = tc.prefix + tc.before
			}
			id, err := Undo(t.Context(), f.Paths, target)
			if err != nil {
				t.Fatal(err)
			}
			if got := f.files(); !maps.Equal(got, want) {
				t.Fatalf("home: %q, want %q", got, want)
			}
			if log := f.list(1); len(log) != 1 || log[0].ID != id || log[0].Undo != target {
				t.Fatalf("history: %+v", log)
			}
		})
	}
}

func (f fixture) conflict(err error, before map[string]string, paths ...string) {
	f.Helper()
	var conflict *ConflictError
	if !errors.As(err, &conflict) || !slices.Equal(conflict.Paths, paths) {
		f.Fatalf("want conflict on %v, got %v", paths, err)
	}
	if got := f.files(); !maps.Equal(got, before) {
		f.Fatalf("home changed: %q -> %q", before, got)
	}
}

func TestUndoConflicts(t *testing.T) {
	for _, tc := range []struct{ name, path, original, recorded, current string }{
		{"adjacent prefix", "MEMORY.md", "before\nkeep\n", "after\nkeep\n", "fresh\nafter\nkeep\n"},
		{"rewritten", "MEMORY.md", "A\n", "B\n", "Y\n"},
		{"duplicate in base", "MEMORY.md", "A\nX\n", "X\nX\n", "Y\nX\n"},
		{"duplicate now", "memory/topic", "A\n", "X\n", "X\nX\n"},
		{"already restored", "MEMORY.md", "A\nB\n", "B\n", "A\nB\n"},
		{"already restored text", "memory/topic", "A\nB\n", "B\n", "A\nB\n"},
		{"skill context", skill, "head\nA\n", "head\nB\n", "changed\nB\n"},
		{"soul context", "SOUL.md", "A\ntail\n", "B\ntail\n", "B\nchanged\n"},
		{"undo heading", "SOUL.md", "# Production\n- test\n- log\n", "# Sandbox\n- test\n- log\n", "# Sandbox\n- test\n- log\n- publish\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			f.write("memory/other", "before\n")
			f.write(tc.path, tc.original)
			f.record("owner")
			f.write("memory/other", "after\n")
			f.write(tc.path, tc.recorded)
			target := f.record("bot")
			f.write(tc.path, tc.current)
			before := f.files()
			_, err := Undo(t.Context(), f.Paths, target)
			f.conflict(err, before, tc.path)
			log := f.list(0)
			if len(log) != 3 || log[0].Author != "owner" || !log[1].CanUndo || log[1].ID != target {
				t.Fatalf("history: %+v", log)
			}
		})
	}
}

func TestUndoSpelling(t *testing.T) {
	for _, tc := range []struct{ author, original, current string }{
		{"bot", "memory/Project.md", "memory/project.md"},
		{"tidy-up", "memory/archive.md", "memory/Archive.md"},
	} {
		t.Run(tc.author, func(t *testing.T) {
			f := setup(t)
			f.write("MEMORY.md", "old\n")
			if tc.author == "bot" {
				f.write(tc.original, "obsolete\n")
			}
			f.record("owner")
			if tc.author == "bot" {
				f.remove(tc.original)
			} else {
				f.write("MEMORY.md", "rejected\n")
			}
			id := f.record(tc.author)
			f.write(tc.current, "current\n")
			before := f.files()
			_, err := Undo(t.Context(), f.Paths, id)
			f.conflict(err, before, tc.original, tc.current)
			if !f.list(2)[1].CanUndo {
				t.Fatal("undo consumed")
			}
		})
	}
}

func TestApply(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	f.write("MEMORY.md", "keep\nbefore\n")
	f.write("SOUL.md", "original\n")
	f.write("memory/old", "old\n")
	base := f.record("owner")
	draft := t.TempDir()
	for name, content := range map[string]string{"MEMORY.md": "keep\nafter\n", "memory/new": "new\n", "SOUL.md": "suggestion\n", skill: "unused\n"} {
		testutil.WriteFile(t, filepath.Join(draft, name), content)
	}
	source := Source{Author: "tidy-up", Run: "r_night", Number: 3}
	f.write("MEMORY.md", "fresh\nkeep\nbefore\n")
	id, err := Apply(ctx, f.Paths, base, draft, source)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"MEMORY.md": "fresh\nkeep\nafter\n", "memory/new": "new\n", "SOUL.md": "original\n"}
	if got := f.files(); !maps.Equal(got, want) {
		t.Fatalf("home: %q", got)
	}
	log := f.list(0)
	if len(log) != 3 || log[0].ID != id || log[0].Source != source || log[1].Author != "owner" || log[2].ID != base {
		t.Fatalf("history: %+v", log)
	}
	f.checkDiff(id, "MEMORY.md", "M", "+after")
	testutil.WriteFile(t, filepath.Join(draft, "MEMORY.md"), want["MEMORY.md"])
	if got, err := Apply(ctx, f.Paths, id, draft, source); err != nil || got != "" || len(f.list(0)) != 3 {
		t.Fatalf("empty apply: %q, %v", got, err)
	}
	_, err = Apply(ctx, f.Paths, base, draft, source)
	f.conflict(err, want, "MEMORY.md", "memory/new", "memory/old")
}

func TestChangesSinceSnapshot(t *testing.T) {
	f := setup(t)
	f.write("MEMORY.md", "before\n")
	f.write("memory/old", "old\n")
	id := f.record("owner")
	f.write("MEMORY.md", "edited\n")
	f.write("memory/new", "new\n")
	f.remove("memory/old")
	before := f.files()
	paths := []string{"MEMORY.md", "memory/new", "memory/old"}
	err := (repo{Paths: f.Paths}).verify(t.Context(), t.TempDir(), id, paths)
	f.conflict(err, before, "MEMORY.md", "memory/new", "memory/old")
	if log := f.list(0); len(log) != 1 || log[0].ID != id {
		t.Fatalf("history: %+v", log)
	}
	if got := testutil.Git(t, f.Home, "--git-dir="+filepath.Join(f.State, "files.git"), "diff", "--cached", "--name-only"); got != "" {
		t.Fatalf("changed index: %q", got)
	}
}

func TestVerifyNames(t *testing.T) {
	f := setup(t)
	f.write("memory/Team/a.md", "old")
	base := f.record("owner")
	f.remove("memory/Team/a.md")
	f.remove("memory/Team")
	f.record("owner")
	r := repo{Paths: f.Paths}
	before := f.files()
	err := r.verify(t.Context(), t.TempDir(), base, []string{"memory/team/b.md"})
	f.conflict(err, before, "memory/team", "memory/Team")
	err = r.verify(t.Context(), t.TempDir(), base, []string{"memory/Plan", "memory/plan"})
	f.conflict(err, before, "memory/plan", "memory/Plan")
	f.write("memory/team/b.md", "current")
	if err := r.verify(t.Context(), t.TempDir(), base, []string{"memory/other.md"}); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyNestedFile(t *testing.T) {
	f := setup(t)
	f.write("MEMORY.md", "old")
	f.record("owner")
	const name = "memory/team/topic.md"
	f.write(name, "owner")
	testutil.Git(t, filepath.Join(f.Home, "memory/team"), "init", "--quiet", "--template=")
	err := (repo{Paths: f.Paths}).verify(t.Context(), t.TempDir(), "HEAD", []string{name})
	var conflict *ConflictError
	if !errors.As(err, &conflict) || !slices.Equal(conflict.Paths, []string{name}) {
		t.Fatal(err)
	}
}

func TestThreeWayMemory(t *testing.T) {
	const base = "# Red\n- docs\n# Blue\n- tests\n"
	const owner = "# Red\n- docs\n- manual only\n# Blue\n- tests\n"
	const draft = "# Red\n- docs\n# Blue\n- auto deploy\n- tests\n"
	const nested = "# Red\n## Notes\n- docs\n- tests\n# Blue\n## Notes\n- docs\n- tests\n"
	const edit = nested + "- publish\n"
	const example = "\n~~~sh\n# example\n~~~\n- tests\n"
	const title = "Sandbox\nDeployment rules\n====\n- test\n- log\n"
	const block = "# Rules\n~~~example\n- test\n- log\n- report\n~~~\n"
	for _, tc := range []struct{ name, base, draft, owner, want string }{
		{"sections", base, draft, owner, "# Red\n- docs\n- manual only\n# Blue\n- auto deploy\n- tests\n"},
		{"draft renames heading", base, strings.Replace(base, "# Blue", "# Green", 1), base + "- private\n", "conflict"},
		{"draft removes heading", base, "# Red\n- docs\n- tests\n", base + "- publish\n", "conflict"},
		{"draft adds heading", base, "# Rules\n" + base, base + "- tests\n", "conflict"},
		{"multiline heading", title, title + "- publish\n", strings.Replace(title, "Sandbox", "Production", 1), "conflict"},
		{"underline", title, strings.Replace(title, "====", "---", 1), title + "- publish\n", "conflict"},
		{"remove fences", block, strings.Replace(block, "- log", "- publish\n- log", 1), "# Rules\n- test\n- log\n- report\n", "conflict"},
		{"missing heading", base, draft, "# Red\n- docs\n- tests\n", "conflict"},
		{"renamed heading", base, draft, "# Red\n- docs\n# Green\n- tests\n", "conflict"},
		{"new heading and replacement", "# Sandbox\n- test\n", "# Sandbox\n- publish\n- test weekly\n", "# Sandbox\n# Production\n- test\n", "conflict"},
		{"removed heading and replacement", base, strings.Replace(draft, "tests", "run tests", 1), "# Red\n- docs\n- tests\n", "conflict"},
		{"distant parent", nested, edit, strings.Replace(nested, "# Blue", "# Green", 1), "conflict"},
		{"distant missing parent", nested, edit, strings.Replace(nested, "# Blue\n", "", 1), "conflict"},
		{"parent before example", "# Blue" + example, "# Blue" + example + "- publish\n", "# Green" + example, "conflict"},
		{"underlined heading", "Blue\n====\n- test\n", "Blue\n====\n- test\n- publish\n", "Green\n====\n- test\n", "conflict"},
		{"rule after list", "## Blue\n- docs\n---\n- test\n", "## Blue\n- docs\n---\n- test\n- publish\n", "## Green\n- docs\n---\n- test\n", "conflict"},
		{"second section", nested, strings.ReplaceAll(nested, "- tests", "- build"), strings.Replace(nested, "# Blue", "# Green", 1), "conflict"},
		{"other section", nested, edit, strings.Replace(nested, "# Red", "# Green", 1), "conflict"},
		{"owner appended", "a\nb\n", "a\nB", "a\nb\nc\n", "conflict"},
		{"adjacent prefix", "before\n", "after\n", "fresh\nbefore\n", "conflict"},
		{"adjacent deletion", "long\nX\n", "long\n", "Y\nX\n", "conflict"},
		{"append without newline", "a\nb", "a\nb\nc", "x\na\nb", "x\na\nb\nc"},
		{"multiple", "a\nb\nc\nd\n", "first\na\nB\nc\nd\nlast\n", "a\nb\nx\ny\nc\nd\n", "conflict"},
		{"no final newline", "a\nb\nc", "a\nnew\nb\nC", "x\na\nb\nc", "x\na\nnew\nb\nC"},
		{"crlf", "a\r\nb\r\n", "a\r\nx\r\nb\r\n", "z\r\na\r\nb\r\n", "z\r\na\r\nx\r\nb\r\n"},
		{"empty", "", "new", "", "new"},
		{"both fill empty", "", "new", "mine", "conflict"},
		{"same gap", "a\nb\n", "a\nx\nb\n", "a\ny\nb\n", "conflict"},
		{"repeat", "a\na\n", "a\nx\na\n", "a\na\na\n", "a\nx\na\na\n"},
		{"identical sections", base + base, base + draft, base, "conflict"},
		{"moved", base, draft, "# Blue\n- tests\n# Red\n- docs\n", "conflict"},
		{"moved line", base, strings.Replace(base, "tests", "build", 1), "# Red\n- tests\n# Blue\n- docs\n", "conflict"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			f.write("MEMORY.md", tc.base)
			id := f.record("owner")
			f.write("MEMORY.md", tc.owner)
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "memory"), 0700); err != nil {
				t.Fatal(err)
			}
			testutil.WriteFile(t, filepath.Join(dir, "MEMORY.md"), tc.draft)
			before := f.files()
			_, err := Apply(t.Context(), f.Paths, id, dir, Source{Author: "tidy-up", Run: "r_test"})
			if tc.want == "conflict" {
				f.conflict(err, before, "MEMORY.md")
			} else if got := f.files()["MEMORY.md"]; err != nil || got != tc.want {
				t.Fatalf("got %q, %v, want %q", got, err, tc.want)
			}
		})
	}
}

func TestUndoSection(t *testing.T) {
	const list = "- Read\n- Review\n- Test\n- Check\n- Report\n- Wait\n- Finish\n"
	const base = "# Production\n" + list + "# Sandbox\n" + list
	const path = "SOUL.md"
	f := setup(t)
	f.write(path, "# Production\n"+list+"# Sandbox\n"+strings.Replace(list, "- Test\n", "- Test\n- Publish\n", 1))
	f.record("owner")
	f.write(path, base)
	id := f.record("bot")
	f.write(path, strings.Replace(base, "# Sandbox", "# Other", 1))
	before := f.files()
	_, err := Undo(t.Context(), f.Paths, id)
	f.conflict(err, before, path)
	f.write(path, strings.Replace(base, "# Sandbox\n- Read", "# Sandbox\n- Read docs", 1))
	if _, err := Undo(t.Context(), f.Paths, id); err != nil {
		t.Fatal(err)
	}
	if got := f.files()[path]; got != "# Production\n"+list+"# Sandbox\n- Read docs\n- Review\n- Test\n- Publish\n- Check\n- Report\n- Wait\n- Finish\n" {
		t.Fatal(got)
	}
}

func TestDirectoryInPlaceOfAddition(t *testing.T) {
	f := setup(t)
	f.write("MEMORY.md", "old")
	base := f.record("owner")
	dir := t.TempDir()
	testutil.WriteFile(t, filepath.Join(dir, "MEMORY.md"), "new")
	testutil.WriteFile(t, filepath.Join(dir, "memory/clients"), "fact")
	if err := os.MkdirAll(filepath.Join(f.Home, "memory/clients"), 0700); err != nil {
		t.Fatal(err)
	}
	before := f.files()
	_, err := Apply(t.Context(), f.Paths, base, dir, Source{Author: "tidy-up"})
	f.conflict(err, before, "memory/clients")
}

func TestFileDirectoryConflict(t *testing.T) {
	const parent = "memory/releases"
	const child = parent + "/project.md"
	for _, tc := range []struct{ name, base, draft string }{
		{"file to directory", parent, child},
		{"directory to file", child, parent},
		{"owner occupies parent", "", child},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			f.write("MEMORY.md", "before")
			if tc.base != "" {
				f.write(tc.base, "topic")
			}
			base := f.record("owner")
			if tc.base == "" {
				f.write(parent, "owner")
			}
			before, dir := f.files(), t.TempDir()
			testutil.WriteFile(t, filepath.Join(dir, "MEMORY.md"), "after")
			testutil.WriteFile(t, filepath.Join(dir, tc.draft), "topic")
			_, err := Apply(t.Context(), f.Paths, base, dir, Source{Author: "tidy-up"})
			f.conflict(err, before, parent)
		})
	}
}

func TestTransferPaths(t *testing.T) {
	const topic = "memory/*.md"
	for _, operation := range []string{"tidy", "undo"} {
		t.Run(operation, func(t *testing.T) {
			f := setup(t)
			f.write(topic, "before\n")
			f.write("SOUL.md", "old")
			base := f.record("owner")
			rename = func(from, to string) error {
				f.write("SOUL.md", "owner")
				f.write("memory/other.md", "also owner")
				return os.Rename(from, to)
			}
			t.Cleanup(func() { rename = os.Rename })
			var id string
			var err error
			if operation == "tidy" {
				dir := t.TempDir()
				testutil.WriteFile(t, filepath.Join(dir, topic), "after\n")
				id, err = Apply(t.Context(), f.Paths, base, dir, Source{Author: "tidy-up"})
			} else {
				f.write(topic, "after\n")
				id, err = Undo(t.Context(), f.Paths, f.record("bot"))
			}
			if err != nil || !slices.Equal(f.list(1)[0].Paths, []string{topic}) {
				t.Fatal(err, f.list(1))
			}
			f.record("owner")
			if e := f.list(1)[0]; e.Author != "owner" || !slices.Equal(e.Paths, []string{"SOUL.md", "memory/other.md"}) {
				t.Fatal(e)
			}
			if operation == "tidy" {
				rename = os.Rename
				if _, err := Undo(t.Context(), f.Paths, id); err != nil || f.files()["SOUL.md"] != "owner" {
					t.Fatal(err, f.files())
				}
			}
		})
	}
}

func TestUndoInsertion(t *testing.T) {
	f := setup(t)
	f.write("MEMORY.md", "red\nblue\nrestore\ntests\n")
	f.record("owner")
	f.write("MEMORY.md", "red\nblue\ntests\n")
	id := f.record("bot")
	f.write("MEMORY.md", "red\nmanual\nblue\ntests\n")
	if _, err := Undo(t.Context(), f.Paths, id); err != nil || f.files()["MEMORY.md"] != "red\nmanual\nblue\nrestore\ntests\n" {
		t.Fatal(err, f.files())
	}
}

func TestInterruptedUndo(t *testing.T) {
	f := setup(t)
	for _, name := range []string{"MEMORY.md", "SOUL.md"} {
		f.write(name, "before\n")
	}
	f.record("owner")
	for _, name := range []string{"MEMORY.md", "SOUL.md"} {
		f.write(name, "after\n")
	}
	id := f.record("bot")
	failure := errors.New("interrupted")
	rename = func(from, to string) error {
		if filepath.Base(to) == "SOUL.md" {
			return failure
		}
		return os.Rename(from, to)
	}
	t.Cleanup(func() { rename = os.Rename })
	if _, err := Undo(t.Context(), f.Paths, id); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if got := f.files(); got["MEMORY.md"] != "after\n" || got["SOUL.md"] != "after\n" {
		t.Fatalf("partial result: %q", got)
	}
	if log := f.list(0); len(log) != 2 || log[0].ID != id || !log[0].CanUndo {
		t.Fatalf("history: %+v", log)
	}
	f.checkDiff(id, "MEMORY.md", "M", "+after")
	f.checkDiff(id, "SOUL.md", "M", "+after")
}

func TestUndoDeleteFailure(t *testing.T) {
	f := setup(t)
	f.write("MEMORY.md", "summary\npreference\n")
	f.record("owner")
	f.write("MEMORY.md", "summary\n")
	f.write("memory/topic", "preference\n")
	id, before := f.record("bot"), f.files()
	dir := filepath.Join(f.Home, "memory")
	if err := os.Chmod(dir, 0500); err != nil {
		t.Fatal(err)
	}
	_, err := Undo(t.Context(), f.Paths, id)
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	if !errors.Is(err, os.ErrPermission) || !maps.Equal(f.files(), before) {
		t.Fatal(err, f.files())
	}
	if _, err := Undo(t.Context(), f.Paths, id); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) crashAfter(id, dir, path string) {
	f.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashBetweenFiles$")
	cmd.Env = append(os.Environ(), "BOTHIST_CRASH="+f.Home, "BOTHIST_STATE="+f.State, "BOTHIST_ID="+id, "BOTHIST_COPY="+dir, "BOTHIST_AFTER="+path)
	out, err := cmd.CombinedOutput()
	if e, ok := err.(*exec.ExitError); !ok || e.ExitCode() != 82 {
		f.Fatal(err, string(out))
	}
}

func TestRecoverSkipsObjects(t *testing.T) {
	f := setup(t)
	dir := filepath.Join(f.State, "files.git")
	stale := []string{"index.lock", "HEAD.lock", "refs/heads/main.lock", "logs/refs/heads/main.lock"}
	for _, name := range stale {
		testutil.WriteFile(t, filepath.Join(dir, name), "")
	}
	probe := filepath.Join(dir, "objects/ab/probe.lock")
	testutil.WriteFile(t, probe, "")
	lock, err := f.Lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	for _, name := range stale {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := os.Stat(probe); err != nil {
		t.Fatal(err)
	}
}

func TestCrashBetweenFiles(t *testing.T) {
	if root := os.Getenv("BOTHIST_CRASH"); root != "" {
		p := Paths{Home: root, State: os.Getenv("BOTHIST_STATE")}
		after := filepath.Join(root, os.Getenv("BOTHIST_AFTER"))
		rename = func(from, to string) error {
			if err := os.Rename(from, to); err != nil {
				t.Fatal(err)
			}
			if from == after || to == after {
				os.Exit(82)
			}
			return nil
		}
		id := os.Getenv("BOTHIST_ID")
		if dir := os.Getenv("BOTHIST_COPY"); dir != "" {
			_, err := Apply(t.Context(), p, id, dir, Source{Author: "tidy-up", Run: "r_crash"})
			t.Fatal(err)
		}
		_, err := Undo(t.Context(), p, id)
		t.Fatal(err)
	}
	for _, kind := range []string{"apply", "undo"} {
		t.Run(kind, func(t *testing.T) {
			f := setup(t)
			f.write("MEMORY.md", "summary\npreference\n")
			id, dir := f.record("owner"), ""
			if kind == "apply" {
				dir = t.TempDir()
				testutil.WriteFile(t, filepath.Join(dir, "MEMORY.md"), "summary\n")
				testutil.WriteFile(t, filepath.Join(dir, "memory/topic"), "preference\n")
			} else {
				f.write("MEMORY.md", "summary\n")
				f.write("memory/topic", "preference\n")
				id = f.record("bot")
			}
			before := f.files()
			f.crashAfter(id, dir, "MEMORY.md")
			if maps.Equal(f.files(), before) {
				t.Fatal("transfer did not start")
			}
			testutil.WriteFile(t, filepath.Join(f.State, "files.git/index.lock"), "")
			if kind == "apply" {
				if f.list(1)[0].ID != id || !maps.Equal(f.files(), before) {
					t.Fatal("history read left a partial transfer", f.files())
				}
			}
			if next, err := Record(t.Context(), f.Paths, Source{Author: "owner"}); err != nil || next != "" || !maps.Equal(f.files(), before) || f.list(1)[0].ID != id {
				t.Fatal(next, err, f.files())
			}
		})
	}
}

func TestEditAfterCrash(t *testing.T) {
	paths := []string{"MEMORY.md", "memory/added", "memory/deleted"}
	for _, stop := range paths {
		for _, edit := range paths {
			t.Run(stop+"/"+edit, func(t *testing.T) {
				f := setup(t)
				f.write(paths[0], "before")
				f.write(paths[2], "deleted")
				id, want, dir := f.record("owner"), f.files(), t.TempDir()
				for _, path := range paths[:2] {
					testutil.WriteFile(t, filepath.Join(dir, path), "after")
				}
				f.crashAfter(id, dir, stop)
				want[edit] = "external"
				if stop == paths[0] && edit == paths[1] {
					want[edit] = "after"
				}
				f.write(edit, want[edit])
				_, err := List(t.Context(), f.Paths, 1)
				f.conflict(err, want, edit)
				if f.list(1)[0].ID != id {
					t.Fatal("lost original version")
				}
			})
		}
	}
}

func TestDirectoryAfterCrash(t *testing.T) {
	const parent, child = "memory/release", "memory/release/plan.md"
	for _, tc := range []struct{ draft, owner string }{{parent, child}, {child, parent}} {
		t.Run(tc.owner, func(t *testing.T) {
			f := setup(t)
			f.write("MEMORY.md", "before")
			id, dir := f.record("owner"), t.TempDir()
			testutil.WriteFile(t, filepath.Join(dir, "MEMORY.md"), "after")
			testutil.WriteFile(t, filepath.Join(dir, tc.draft), "draft")
			f.crashAfter(id, dir, "MEMORY.md")
			f.write(tc.owner, "owner")
			_, err := List(t.Context(), f.Paths, 1)
			f.conflict(err, map[string]string{"MEMORY.md": "before", tc.owner: "owner"}, parent)
			if _, err := os.Stat(filepath.Join(f.State, "pending")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			f.record("owner")
		})
	}
}

func TestUndoArchiveDirectory(t *testing.T) {
	f := setup(t)
	f.write("MEMORY.md", "old")
	f.record("owner")
	f.write("MEMORY.md", "new")
	id := f.record("tidy-up")
	f.write("memory/archive.md/plan", "owner")
	before := f.files()
	_, err := Undo(t.Context(), f.Paths, id)
	f.conflict(err, before, "memory/archive.md")
}

func TestCommittedTransferSurvivesCleanupFailure(t *testing.T) {
	f := setup(t)
	f.write("MEMORY.md", "before\n")
	f.record("owner")
	f.write("MEMORY.md", "after\n")
	id := f.record("bot")
	rename = func(from, to string) error {
		if err := os.Rename(from, to); err != nil {
			return err
		}
		return os.Chmod(f.State, 0500)
	}
	t.Cleanup(func() { rename = os.Rename })
	undo, err := Undo(t.Context(), f.Paths, id)
	if e := os.Chmod(f.State, 0700); e != nil {
		t.Fatal(e)
	}
	pending := filepath.Join(f.State, "pending")
	if _, e := os.Stat(pending); e != nil || err != nil || undo == "" {
		t.Fatal(e, err, undo)
	}
	lock, err := (Paths{State: f.State}).Lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
	if _, err := os.Stat(pending); !errors.Is(err, os.ErrNotExist) || f.files()["MEMORY.md"] != "before\n" || f.list(1)[0].ID != undo {
		t.Fatal(err, f.files())
	}
}

func TestUndoTidy(t *testing.T) {
	for _, archive := range []string{"", "previous"} {
		t.Run(archive, func(t *testing.T) {
			f := setup(t)
			f.write("MEMORY.md", "kept\noriginal\n")
			f.write("memory/lost", "restored\n")
			if archive != "" {
				f.write("memory/archive.md", archive)
			}
			f.record("owner")
			f.write("MEMORY.md", "kept\nwrong\n")
			f.remove("memory/lost")
			f.write("memory/new", "added")
			if archive == "" {
				f.write("memory/archive.md", "from night\n")
			}
			target := f.record("tidy-up")
			f.write("MEMORY.md", "fresh\nkept\nwrong\n")
			id, err := Undo(t.Context(), f.Paths, target)
			if err != nil {
				t.Fatal(err)
			}
			got, log := f.files(), f.list(0)
			text := got["memory/archive.md"]
			delete(got, "memory/archive.md")
			if !maps.Equal(got, map[string]string{"MEMORY.md": "fresh\nkept\noriginal\n", "memory/lost": "restored\n"}) ||
				len(log) != 4 || log[0].ID != id || log[0].Undo != target || !slices.Contains(log[0].Paths, "memory/archive.md") {
				t.Fatal(got, log)
			}
			for _, word := range []string{archive, time.Now().Format(time.DateOnly), "undone by owner", "wrong", "added"} {
				if !strings.Contains(text, word) {
					t.Errorf("%q missing in %q", word, text)
				}
			}
			for _, word := range []string{"original", "kept", "restored", "fresh"} {
				if strings.Contains(text, word) {
					t.Errorf("marked %q in %q", word, text)
				}
			}
		})
	}
}

func TestInterruptedTidy(t *testing.T) {
	f := setup(t)
	f.write("MEMORY.md", "old\n")
	f.write("memory/deleted", "existing\n")
	f.write("memory/last", "last\n")
	base, before := f.record("owner"), f.files()
	draft := t.TempDir()
	for _, name := range []string{"MEMORY.md", "memory/added", "memory/last"} {
		testutil.WriteFile(t, filepath.Join(draft, name), "new\n")
	}
	failure := errors.New("interrupted")
	rename = func(from, to string) error {
		if filepath.Base(to) == "last" {
			return failure
		}
		return os.Rename(from, to)
	}
	t.Cleanup(func() { rename = os.Rename })
	if _, err := Apply(t.Context(), f.Paths, base, draft, Source{Author: "tidy-up", Run: "r_night"}); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if got := f.files(); !maps.Equal(got, before) || len(f.list(0)) != 1 {
		t.Fatalf("partial transfer: %q", got)
	}
}
