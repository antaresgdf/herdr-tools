package bot

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"strings"
	"time"
)

type Template struct {
	ID, Name, Description, Questions, Filter, Rule string
	Requirements                                   []struct{ Name, Check, Hint string }
}

func TemplateIDs() []string {
	paths, _ := fs.Glob(files, "templates/*/template.json")
	for i, file := range paths {
		paths[i] = path.Base(path.Dir(file))
	}
	return paths
}

func ReadTemplate(id string) (Template, error) {
	data, err := files.ReadFile("templates/" + id + "/template.json")
	if err != nil {
		return Template{}, ArgumentError(fmt.Sprintf("unknown template %q", id))
	}
	t := Template{ID: id}
	err = json.Unmarshal(data, &t)
	return t, err
}

func (b Bot) UnsetProject() string { return filepath.Join(b.Home, ".project-not-set") }

func (t Template) install(b Bot, purpose string) error {
	data := struct{ Name, Purpose string }{b.Name, purpose}
	if _, err := b.render("SOUL.md", path.Join(t.ID, "SOUL.md"), data); err != nil {
		return err
	}
	if t.ID == "" {
		return b.WriteJSON("automations.json", json.RawMessage("[]"))
	}
	dir := "templates/" + t.ID + "/"
	skills, _ := fs.Glob(files, dir+"skills/*/SKILL.md")
	for _, file := range skills {
		if _, err := b.render(strings.TrimPrefix(file, dir), strings.TrimPrefix(file, "templates/"), b); err != nil {
			return err
		}
	}
	project, _ := json.Marshal(b.UnsetProject())
	rules := struct{ Rule, Since, Project string }{t.Rule, b.Tidy.Since.Format(time.RFC3339Nano), string(project)}
	_, err := b.render("automations.json", t.ID+"/automations.json.tmpl", rules)
	return err
}
