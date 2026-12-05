// Package config loads and validates restoreproof.yml.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"

	"gopkg.in/yaml.v3"
)

// Engine names supported by the runner.
const (
	Postgres = "postgres"
	MySQL    = "mysql"
)

var (
	nameRe = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)
	tagRe  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
)

// Config is the top-level restoreproof.yml document.
type Config struct {
	Version int     `yaml:"version"`
	Drills  []Drill `yaml:"drills"`
}

// Drill describes one restore drill.
type Drill struct {
	Name          string `yaml:"name"`
	Engine        string `yaml:"engine"`
	EngineVersion string `yaml:"engine_version"`
	Source        Source `yaml:"source"`
	Format        string `yaml:"format"`
	Checks        Checks `yaml:"checks"`
}

// Source selects where the backup comes from. Exactly one field is set.
type Source struct {
	S3      *S3Source `yaml:"s3"`
	File    string    `yaml:"file"`
	Command string    `yaml:"command"`
}

// S3Source is an S3-compatible location; the newest object under Prefix is used.
type S3Source struct {
	Bucket   string `yaml:"bucket"`
	Prefix   string `yaml:"prefix"`
	Region   string `yaml:"region"`
	Endpoint string `yaml:"endpoint"`
}

// Checks are the verification assertions run after restore.
type Checks struct {
	MinTables         *int         `yaml:"min_tables"`
	Tables            []TableCheck `yaml:"tables"`
	Queries           []QueryCheck `yaml:"queries"`
	MaxRestoreSeconds *float64     `yaml:"max_restore_seconds"`
	MaxBackupAgeHours *float64     `yaml:"max_backup_age_hours"`
}

// TableCheck asserts a minimum exact row count.
type TableCheck struct {
	Name    string `yaml:"name"`
	MinRows int64  `yaml:"min_rows"`
}

// QueryCheck asserts that SQL returns a single truthy value.
type QueryCheck struct {
	Name string `yaml:"name"`
	SQL  string `yaml:"sql"`
}

// Load reads and validates the config file at path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading config: %w", err)
	}
	return Parse(data)
}

// Parse decodes, defaults and validates a config document.
func Parse(data []byte) (*Config, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var cfg Config
	if err := dec.Decode(&cfg); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("config is empty")
		}
		return nil, fmt.Errorf("parsing config: %w", err)
	}
	cfg.applyDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (c *Config) applyDefaults() {
	for i := range c.Drills {
		d := &c.Drills[i]
		switch d.Engine {
		case Postgres:
			setDefault(&d.EngineVersion, "16")
			setDefault(&d.Format, "custom")
		case MySQL:
			setDefault(&d.EngineVersion, "8")
			setDefault(&d.Format, "plain")
		}
	}
}

func setDefault(s *string, v string) {
	if *s == "" {
		*s = v
	}
}

// Validate reports every problem found, one per line.
func (c *Config) Validate() error {
	var errs []error
	if c.Version != 1 {
		errs = append(errs, fmt.Errorf("version: must be 1 (got %d)", c.Version))
	}
	if len(c.Drills) == 0 {
		errs = append(errs, errors.New("drills: at least one drill is required"))
	}
	seen := map[string]bool{}
	for i, d := range c.Drills {
		label := fmt.Sprintf("drills[%d]", i)
		if d.Name != "" {
			label += " (" + d.Name + ")"
		}
		for _, e := range d.validate() {
			errs = append(errs, fmt.Errorf("%s: %w", label, e))
		}
		if seen[d.Name] {
			errs = append(errs, fmt.Errorf("%s: duplicate drill name", label))
		}
		seen[d.Name] = true
	}
	return errors.Join(errs...)
}

func (d Drill) validate() []error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }

	if !nameRe.MatchString(d.Name) {
		add("name %q is invalid: use 1-64 characters from [a-z0-9-]", d.Name)
	}
	switch d.Engine {
	case Postgres:
		if d.Format != "custom" && d.Format != "plain" {
			add("format %q is invalid for postgres: use custom or plain", d.Format)
		}
	case MySQL:
		if d.Format != "plain" {
			add("format %q is invalid for mysql: use plain", d.Format)
		}
	default:
		add("engine %q is invalid: use postgres or mysql", d.Engine)
	}
	if d.EngineVersion != "" && !tagRe.MatchString(d.EngineVersion) {
		add("engine_version %q is not a valid docker image tag", d.EngineVersion)
	}
	if err := d.Source.validate(); err != nil {
		add("source: %v", err)
	}
	errs = append(errs, d.Checks.validate()...)
	return errs
}

func (s Source) validate() error {
	n := 0
	if s.S3 != nil {
		n++
	}
	if s.File != "" {
		n++
	}
	if s.Command != "" {
		n++
	}
	if n != 1 {
		return fmt.Errorf("exactly one of s3, file or command must be set (found %d)", n)
	}
	if s.S3 != nil && s.S3.Bucket == "" {
		return errors.New("s3.bucket is required")
	}
	return nil
}

func (k Checks) validate() []error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	if k.MinTables != nil && *k.MinTables < 0 {
		add("checks.min_tables must be >= 0")
	}
	if k.MaxRestoreSeconds != nil && *k.MaxRestoreSeconds <= 0 {
		add("checks.max_restore_seconds must be > 0")
	}
	if k.MaxBackupAgeHours != nil && *k.MaxBackupAgeHours <= 0 {
		add("checks.max_backup_age_hours must be > 0")
	}
	for i, t := range k.Tables {
		if t.Name == "" {
			add("checks.tables[%d].name is required", i)
		}
		if t.MinRows < 0 {
			add("checks.tables[%d].min_rows must be >= 0", i)
		}
	}
	for i, q := range k.Queries {
		if q.Name == "" {
			add("checks.queries[%d].name is required", i)
		}
		if q.SQL == "" {
			add("checks.queries[%d].sql is required", i)
		}
	}
	return errs
}

// Select returns the drills to run: all of them, or only the named one.
func (c *Config) Select(name string) ([]Drill, error) {
	if name == "" {
		return c.Drills, nil
	}
	for _, d := range c.Drills {
		if d.Name == name {
			return []Drill{d}, nil
		}
	}
	return nil, fmt.Errorf("drill %q not found in config", name)
}
