package config

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	yaml "github.com/goccy/go-yaml"
)

// LabConfigError describes everything wrong with one lab's configuration. A
// lab in error is unusable until the operator fixes it, but it never stops
// any other lab from resolving.
type LabConfigError struct {
	// Name is the lab's resolved name. A lab file that could not be parsed
	// is named from its top-level name key when a generic YAML read, or a
	// text match on its name line, can find one, and from its filename stem
	// otherwise. When that stem is also the name of a lab that parsed, the
	// file is filed under the stem plus " (unparsed file)".
	Name string

	// Sources lists every place the lab is defined, in resolution order:
	// "config.yml (inline)" or a lab file's path. A duplicate name lists
	// each of its definitions, and names an inline definition by its key,
	// as `config.yml (inline, key "a")`.
	Sources []string

	// Issues holds one entry per problem found, without the lab-name prefix
	// the Validate* functions put on their messages.
	Issues []string

	// VnetIDCollisions lists every vnet ID collision this lab is part of,
	// sorted by ID. Each one also appears in Issues as its Issue text.
	VnetIDCollisions []VnetIDCollision
}

// Error renders the lab's name and sources on the first line, then one
// indented line per issue. A multi-line issue, such as a YAML parse error
// that quotes the offending source line, keeps its continuation lines
// indented under its own bullet.
func (e *LabConfigError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "lab %q in %s is misconfigured:", e.Name, strings.Join(e.Sources, " and "))
	for _, issue := range e.Issues {
		b.WriteString("\n  - ")
		b.WriteString(strings.ReplaceAll(strings.TrimRight(issue, "\n"), "\n", "\n    "))
	}
	return b.String()
}

// UnparsedLabFile is a lab file whose content could not be decoded into a
// lab at all, because it could not be read, is not valid YAML, or does not
// match the lab schema. Nothing about what it defines is known, including
// whether it shares another lab's NFS export or how much storage it reserves.
type UnparsedLabFile struct {
	// Name is the name its LabConfigError is filed under.
	Name string
	// Path is the file's path, or "config.yml (inline)" for an inline entry.
	Path string
	// Inline is true for an entry defined under labs: in config.yml rather
	// than for a lab file.
	Inline bool
	// Key is the entry's key under labs: in config.yml. It is set only when
	// Inline is true.
	Key string
}

// Describe names the entry the way an operator finds it: "lab file <path>"
// for a lab file, or `inline lab entry "<key>" in config.yml` for one
// defined under labs: in config.yml.
func (u UnparsedLabFile) Describe() string {
	if u.Inline {
		return fmt.Sprintf("inline lab entry %q in config.yml", u.Key)
	}
	return "lab file " + u.Path
}

// LabSet is the per-lab result of resolving every configured lab. One
// misconfigured lab lands in Errors (and, when it parsed, in Invalid) while
// every other lab still resolves into Valid.
type LabSet struct {
	// Valid holds every lab that parsed and passed every check, keyed by
	// name. Only these labs may be targeted by a lab verb.
	Valid map[string]*Lab

	// Invalid holds every lab that parsed but is in error, keyed by name.
	// For a duplicate name it holds the first definition found. Cross-lab
	// checks (NFS export membership, the capacity gate) still count these.
	Invalid map[string]*Lab

	// Colliding holds every lab that parsed whose only problems are vnet ID
	// collisions with other labs, keyed by name. Each is also in Invalid and
	// Errors, so every check that treats a misconfigured lab with care still
	// does. A verb that never creates, changes, or deletes network state may
	// still act on one of these labs. A lab that names one vnet ID twice
	// itself, or that has any other problem, is never in Colliding.
	Colliding map[string]*Lab

	// VnetIDCollisions lists every vnet ID that more than one place uses,
	// sorted by ID.
	VnetIDCollisions []VnetIDCollision

	// Shadowed holds every later definition of a duplicated name, in
	// resolution order. They are in error with the first definition, and
	// cross-lab checks count them too.
	Shadowed []*Lab

	// Errors holds one LabConfigError per lab name in error, whether or not
	// the lab parsed.
	Errors map[string]*LabConfigError

	// Unparsed lists every lab file and inline entry whose content is
	// unknown, sorted by path and then name. That covers an entry that could
	// not be read, is not valid YAML, does not match the lab schema, or is
	// empty. A lab file with no readable name is filed under its filename
	// stem, or under the stem plus " (unparsed file)" when a lab that parsed
	// already has that name.
	Unparsed []UnparsedLabFile

	// Provenance maps every lab name, valid or in error, to the first source
	// that defines it: "config.yml (inline)" or a lab file's path.
	Provenance map[string]string
}

// Parsed returns every lab that parsed, valid or not, keyed by name, which is
// Valid and Invalid merged into a new map. Shadowed definitions are not
// included, since they share a name with an Invalid entry.
func (s *LabSet) Parsed() map[string]*Lab {
	out := make(map[string]*Lab, len(s.Valid)+len(s.Invalid))
	maps.Copy(out, s.Valid)
	maps.Copy(out, s.Invalid)
	return out
}

// SortedErrors returns every per-lab error in lab-name order.
func (s *LabSet) SortedErrors() []*LabConfigError {
	names := make([]string, 0, len(s.Errors))
	for name := range s.Errors {
		names = append(names, name)
	}
	sort.Strings(names)

	out := make([]*LabConfigError, len(names))
	for i, name := range names {
		out[i] = s.Errors[name]
	}
	return out
}

// Err joins every per-lab error in lab-name order, or returns nil when every
// lab resolved.
func (s *LabSet) Err() error {
	sorted := s.SortedErrors()
	if len(sorted) == 0 {
		return nil
	}
	errs := make([]error, len(sorted))
	for i, e := range sorted {
		errs[i] = e
	}
	return errors.Join(errs...)
}

// labEntry is one definition found while collecting labs: an inline entry or
// one lab file. lab is nil when the definition could not be decoded, and
// issue then says why.
type labEntry struct {
	name   string
	source string
	// inlineKey is the entry's key under labs: in config.yml. It is empty for
	// a lab file.
	inlineKey string
	lab       *Lab
	issue     string
	unparsed  bool
	// stemOnly is true for an unparsed lab file named from its filename stem
	// because nothing in it could be read as a name. Its real name is
	// unknown, so it must never count as a duplicate of a lab that parsed.
	stemOnly bool
}

// inline reports whether e was defined under labs: in config.yml.
func (e labEntry) inline() bool {
	return e.inlineKey != ""
}

// label names e's source for a duplicate-name error: a lab file's path, or
// the inline key, since every inline entry shares one provenance string.
func (e labEntry) label() string {
	if e.inline() {
		return fmt.Sprintf("config.yml (inline, key %q)", e.inlineKey)
	}
	return e.source
}

// unparsedKeySuffix is appended to the stem of an unparsed lab file whose
// real name is unknown, when that stem is also the name of a lab that parsed.
const unparsedKeySuffix = " (unparsed file)"

// scalarName renders a generic YAML scalar the way the lab name would read
// when written out, or reports false when v is not a non-empty scalar.
func scalarName(v any) (string, bool) {
	switch v.(type) {
	case string, bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		name := fmt.Sprint(v)
		return name, name != ""
	default:
		return "", false
	}
}

// topLevelNameLine finds a top-level "name:" line in YAML text that did not
// parse, so the file can still be filed under the name its author gave it.
var topLevelNameLine = regexp.MustCompile(`(?m)^name:[ \t]*["']?([^"'#\s]+)`)

// collectLabEntries gathers every lab definition from cfg's inline Labs map
// (in key order) and from every file its Include globs and LabsDir match (in
// glob order, each file once), without judging names or content. The only
// error it returns is a malformed glob, which is not about any one lab.
func collectLabEntries(cfg *Config, configPath string) ([]labEntry, error) {
	keys := make([]string, 0, len(cfg.Labs))
	for key := range cfg.Labs {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	entries := make([]labEntry, 0, len(keys))
	for _, key := range keys {
		lab := cfg.Labs[key]
		if lab == nil {
			entries = append(entries, labEntry{
				name:      key,
				source:    inlineLabProvenance,
				inlineKey: key,
				issue:     "the inline labs entry is empty (null); give it a lab definition or remove it",
				unparsed:  true,
			})
			continue
		}

		name := lab.Name
		if name == "" {
			name = key
		}

		// An entry that failed to decode defines nothing pmx can read, so its
		// content counts as unknown, like a lab file that does not parse.
		if lab.decodeErr != nil {
			// Render the error with its line and column but no source lines:
			// the lines around an inline entry are config.yml's own, which can
			// hold default_user_password or a context's secret.
			entries = append(entries, labEntry{
				name:      name,
				source:    inlineLabProvenance,
				inlineKey: key,
				issue: fmt.Sprintf("the inline labs entry %q does not match the lab schema: %s",
					key, yaml.FormatError(lab.decodeErr, false, false)),
				unparsed: true,
			})
			continue
		}

		// Copy so callers that keep a reference to cfg.Labs after this call
		// never observe a Name we defaulted on their behalf.
		labCopy := *lab
		labCopy.Name = name
		entries = append(entries, labEntry{name: name, source: inlineLabProvenance, inlineKey: key, lab: &labCopy})
	}

	globs := make([]string, 0, len(cfg.Include)+1)
	globs = append(globs, cfg.Include...)
	if cfg.LabsDir != "" {
		globs = append(globs, filepath.Join(cfg.LabsDir, "*.yaml"))
	}

	baseDir := filepath.Dir(configPath)

	// One file can match several globs (labs_dir is sugar for an include
	// entry, so an explicit include of the same directory overlaps it);
	// load each distinct file exactly once.
	seenFiles := make(map[string]bool)

	for _, pattern := range globs {
		resolvedPattern := pattern
		if !filepath.IsAbs(resolvedPattern) {
			resolvedPattern = filepath.Join(baseDir, resolvedPattern)
		}

		matches, err := filepath.Glob(resolvedPattern)
		if err != nil {
			return nil, fmt.Errorf("expand lab include glob %q: %w", pattern, err)
		}

		for _, file := range matches {
			canonical := file
			if abs, absErr := filepath.Abs(file); absErr == nil {
				canonical = abs
			}
			if seenFiles[canonical] {
				continue
			}
			seenFiles[canonical] = true

			entries = append(entries, readLabFile(file))
		}
	}

	separateUnparsedStems(entries)

	return entries, nil
}

// separateUnparsedStems renames every unparsed lab file that is named only
// from its filename stem when another definition holds that name. Such a
// file's real name is unknown, so it is not a duplicate of the lab that
// holds the name; it moves to a key no lab name can take, and it stays
// unparsed so every cross-lab check still treats its content as unknown.
func separateUnparsedStems(entries []labEntry) {
	taken := make(map[string]bool, len(entries))
	for _, e := range entries {
		if !e.stemOnly {
			taken[e.name] = true
		}
	}
	for i := range entries {
		if entries[i].stemOnly && taken[entries[i].name] {
			entries[i].name += unparsedKeySuffix
		}
	}
}

// readLabFile reads and parses path as a bare single-lab YAML document: the
// file body is one Lab, not a Config wrapping a labs map. It never fails as
// a whole. A file it cannot decode comes back with lab nil and an issue
// naming the file and the cause.
//
// Two checks guard against a silently accepted phantom lab:
//   - The document must decode to a non-empty mapping. An empty file, a
//     whitespace- or comment-only file, and an explicit "{}" all decode
//     without error into a hollow map; each is reported here rather than
//     handed back as a zero-value Lab named after the filename stem.
//   - The mapping is decoded into Lab with yaml.Strict(), so an unknown
//     top-level key is reported by name instead of being silently dropped.
//     This catches both a typo'd field (e.g. "vxlan_tg") and a Config-shaped
//     file (a "labs:" wrapper map plausibly copy-pasted from config.yml),
//     which would otherwise unmarshal into an empty Lab with every field at
//     its zero value.
//
// The entry is named from the lab's decoded name when the file decodes, and
// from the file's top-level name key otherwise, so a file that fails the
// strict decode is still filed under the name the operator gave it. A name
// written as a bare YAML number or bool counts as a name. When the YAML does
// not parse at all, a top-level "name:" line is read as text. A file that
// yields no name is filed under its filename stem and marked stemOnly.
func readLabFile(path string) labEntry {
	entry := labEntry{
		name:     strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)),
		source:   path,
		stemOnly: true,
	}

	data, err := os.ReadFile(path) //nolint:gosec // G304: path comes from a caller-configured include glob, not untrusted input
	if err != nil {
		entry.issue = fmt.Sprintf("cannot read lab file %s: %v", path, err)
		entry.unparsed = true
		return entry
	}

	var probe map[string]any
	if err := yaml.Unmarshal(data, &probe); err != nil {
		if m := topLevelNameLine.FindSubmatch(data); m != nil {
			entry.name = string(m[1])
			entry.stemOnly = false
		}
		entry.issue = fmt.Sprintf("lab file %s is not valid YAML: %v", path, err)
		entry.unparsed = true
		return entry
	}
	if len(probe) == 0 {
		entry.issue = fmt.Sprintf("lab file %s is empty; it needs a lab definition with at least one field", path)
		entry.unparsed = true
		return entry
	}

	var lab Lab
	if err := yaml.UnmarshalWithOptions(data, &lab, yaml.Strict()); err != nil {
		if name, ok := scalarName(probe["name"]); ok {
			entry.name = name
			entry.stemOnly = false
		}
		entry.issue = fmt.Sprintf("lab file %s does not match the lab schema: %v", path, err)
		entry.unparsed = true
		return entry
	}

	if lab.Name != "" {
		entry.name = lab.Name
	}
	entry.stemOnly = false
	lab.Name = entry.name
	entry.lab = &lab
	return entry
}

// ResolveLabSet merges cfg's inline Labs map with the labs loaded from
// cfg.Include globs and cfg.LabsDir (sugar for one more include glob), and
// sorts every lab into Valid or into a per-lab error. configPath is the
// config file's own path. Relative globs are resolved against its
// directory, and it is the file stat'd for the 0600 enforcement below.
//
// Resolution order:
//  1. Inline cfg.Labs entries, in key order. An entry's Name defaults to its
//     map key when empty.
//  2. cfg.LabsDir, when non-empty, becomes one more include glob
//     (filepath.Join(cfg.LabsDir, "*.yaml")). It is pure sugar, the same code
//     path as an explicit entry in cfg.Include.
//  3. Every glob (relative ones resolved against configPath's directory,
//     absolute ones used as-is) is expanded with filepath.Glob. A glob
//     matching zero files is not an error. Each matched file is parsed as a
//     bare single-lab YAML document (see readLabFile) and named from an
//     explicit top-level name key in the file, else the filename stem. A
//     file matched by more than one glob is loaded once.
//
// Each of these problems puts the lab it concerns in error and leaves every
// other lab alone:
//   - a nil inline entry, or a lab file that is empty, unreadable, not valid
//     YAML, or not a valid lab document;
//   - a name defined by more than one source, which puts that name in error
//     and lists every source;
//   - a vnet ID that more than one place uses, which puts every lab involved
//     in error, recorded as structured data in LabConfigError.VnetIDCollisions
//     and LabSet.VnetIDCollisions. A lab whose only problems are collisions
//     with other labs is also listed in LabSet.Colliding;
//   - any issue ValidateTopology, ValidateStorage, ValidateNetworkZone, or
//     ValidateNodeOverrideStorage reports for the lab.
//
// The returned error is reserved for problems that are not about one lab: a
// nil cfg, a malformed include glob, and a config file that sets
// default_user_password while being group- or world-accessible, which must
// be chmod 0600. When no secret is configured, no stat is performed. This is
// a library function, so it never prints anything.
func ResolveLabSet(cfg *Config, configPath string) (*LabSet, error) {
	if cfg == nil {
		return nil, errors.New("resolve labs: config is nil")
	}

	entries, err := collectLabEntries(cfg, configPath)
	if err != nil {
		return nil, err
	}

	if cfg.DefaultUserPassword != "" {
		info, err := os.Stat(configPath)
		if err != nil {
			return nil, fmt.Errorf("stat config %s: %w", configPath, err)
		}
		// groupWorldDirMask (writer.go) is the same group/other rwx mask
		// regardless of whether the target is a directory or, as here, the
		// config file itself.
		if info.Mode().Perm()&groupWorldDirMask != 0 {
			return nil, fmt.Errorf(
				"config file %s is group- or world-accessible (%04o) but sets default_user_password; chmod 0600 %s",
				configPath, info.Mode().Perm(), configPath)
		}
	}

	set := &LabSet{
		Valid:      make(map[string]*Lab),
		Invalid:    make(map[string]*Lab),
		Colliding:  make(map[string]*Lab),
		Errors:     make(map[string]*LabConfigError),
		Provenance: make(map[string]string),
	}

	parsed := make(map[string]*Lab)
	sources := make(map[string][]string)
	labels := make(map[string][]string)
	issues := make(map[string][]string)
	var order []string

	for _, e := range entries {
		if _, seen := sources[e.name]; !seen {
			order = append(order, e.name)
			set.Provenance[e.name] = e.source
		}
		sources[e.name] = append(sources[e.name], e.source)
		labels[e.name] = append(labels[e.name], e.label())

		if e.issue != "" {
			issues[e.name] = append(issues[e.name], e.issue)
		}
		if e.unparsed {
			set.Unparsed = append(set.Unparsed, UnparsedLabFile{
				Name:   e.name,
				Path:   e.source,
				Inline: e.inline(),
				Key:    e.inlineKey,
			})
		}
		if e.lab == nil {
			continue
		}
		if _, taken := parsed[e.name]; taken {
			set.Shadowed = append(set.Shadowed, e.lab)
			continue
		}
		parsed[e.name] = e.lab
	}
	slices.SortStableFunc(set.Unparsed, func(a, b UnparsedLabFile) int {
		return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.Name, b.Name))
	})

	// A name defined more than once lists each definition by its path, or by
	// its inline key, since every inline entry has the same provenance.
	for name, srcs := range labels {
		if len(srcs) > 1 {
			sources[name] = srcs
		}
	}

	for _, name := range order {
		if srcs := sources[name]; len(srcs) > 1 {
			dup := fmt.Sprintf(
				"duplicate lab %q is defined in %s; rename or remove all but one definition",
				name, strings.Join(srcs, " and "))
			issues[name] = append([]string{dup}, issues[name]...)
		}
	}

	applyVnetIDDefaults(parsed)
	for _, lab := range set.Shadowed {
		if lab.Network.VnetID == "" {
			lab.Network.VnetID = DeriveVnetID(lab.Name)
		}
	}

	set.VnetIDCollisions = findVnetIDCollisions(parsed, set.Shadowed)
	collisionsOf := make(map[string][]VnetIDCollision)
	for _, c := range set.VnetIDCollisions {
		for _, name := range c.Labs() {
			issues[name] = append(issues[name], c.Issue())
			collisionsOf[name] = append(collisionsOf[name], c)
		}
	}

	for _, name := range order {
		lab, ok := parsed[name]
		if !ok {
			continue
		}
		issues[name] = append(issues[name], labValidationIssues(name, lab)...)
	}

	for _, name := range order {
		lab, isParsed := parsed[name]
		if len(issues[name]) == 0 {
			if isParsed {
				set.Valid[name] = lab
				continue
			}
			// Every definition that fails to decode carries its own issue, so
			// a name with neither a lab nor an issue should not exist. Report
			// it rather than let a nil lab into Valid.
			issues[name] = []string{"the lab definition could not be read"}
		}
		set.Errors[name] = &LabConfigError{
			Name:             name,
			Sources:          sources[name],
			Issues:           issues[name],
			VnetIDCollisions: collisionsOf[name],
		}
		if isParsed {
			set.Invalid[name] = lab
			if onlyCollidesWithOtherLabs(name, issues[name], collisionsOf[name]) {
				set.Colliding[name] = lab
			}
		}
	}

	return set, nil
}

// onlyCollidesWithOtherLabs reports whether every one of a lab's issues is a
// vnet ID collision, and the lab names each colliding ID exactly once, so
// every collision is with another lab rather than within this one.
func onlyCollidesWithOtherLabs(name string, issues []string, collisions []VnetIDCollision) bool {
	if len(collisions) == 0 || len(issues) != len(collisions) {
		return false
	}
	for _, c := range collisions {
		if c.usesBy(name) != 1 {
			return false
		}
	}
	return true
}

// labValidationIssues runs ValidateTopology, ValidateStorage,
// ValidateNetworkZone, and ValidateNodeOverrideStorage against lab and
// returns every issue found, each without the `lab "<name>": ` prefix those
// functions add, since LabConfigError names the lab once.
func labValidationIssues(name string, lab *Lab) []string {
	var raw []string
	raw = append(raw, ValidateTopology(name, lab.Topology)...)
	raw = append(raw, ValidateStorage(name, lab.Storage)...)
	raw = append(raw, ValidateNetworkZone(name, lab.Network)...)
	raw = append(raw, ValidateNodeOverrideStorage(name, lab)...)

	prefix := fmt.Sprintf("lab %q: ", name)
	out := make([]string, len(raw))
	for i, issue := range raw {
		out[i] = strings.TrimPrefix(issue, prefix)
	}
	return out
}
