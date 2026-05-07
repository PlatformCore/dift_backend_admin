package alert

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// RuleFile represents a YAML rule file structure.
type RuleFile struct {
	Groups []RuleGroup `yaml:"groups"`
}

type RuleGroup struct {
	Name  string `yaml:"name"`
	Rules []Rule `yaml:"rules"`
}

// LoadRulesFromDir recursively loads all *.yaml / *.yml rule files from dir.
func LoadRulesFromDir(dir string) ([]*Rule, error) {
	var all []*Rule

	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(path))
		if ext != ".yaml" && ext != ".yml" {
			return nil
		}

		rules, err := loadFile(path)
		if err != nil {
			return fmt.Errorf("load %q: %w", path, err)
		}
		all = append(all, rules...)
		return nil
	})

	return all, err
}

func loadFile(path string) ([]*Rule, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var rf RuleFile
	if err := yaml.Unmarshal(data, &rf); err != nil {
		return nil, fmt.Errorf("yaml unmarshal: %w", err)
	}

	var rules []*Rule
	for _, group := range rf.Groups {
		for i := range group.Rules {
			r := group.Rules[i]
			r.Group = group.Name
			rules = append(rules, &r)
		}
	}
	return rules, nil
}
