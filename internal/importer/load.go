package importer

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"

	"gopkg.in/yaml.v3"
)

// LoadYAML reads one document. Unknown fields are rejected so typos surface.
func LoadYAML(r io.Reader) (*Document, error) {
	dec := yaml.NewDecoder(r)
	dec.KnownFields(true)
	var doc Document
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("yaml: document is empty")
		}
		return nil, fmt.Errorf("yaml: %w", err)
	}
	doc.Normalize()
	return &doc, nil
}

const attributePrefix = "attr."

// LoadCSV reads entities and relationships from CSV. Either reader may be nil.
//
// Entity columns: key, kind, name, description.
// Relationship columns: type, source, target, dependency_mode, criticality,
// substitutability, failover_time.
// Any column named attr.<name> becomes a string attribute; blank cells are
// skipped. Only key, kind and name (entities) and type, source and target
// (relationships) are required.
func LoadCSV(source string, entities, relationships io.Reader) (*Document, error) {
	doc := &Document{Source: source}

	if entities != nil {
		err := readCSV(entities, []string{"key", "kind", "name"}, []string{"description"},
			func(line int, col map[string]string, attrs map[string]any) error {
				doc.Entities = append(doc.Entities, EntitySpec{
					Key: col["key"], Kind: col["kind"], Name: col["name"],
					Description: col["description"], Attributes: attrs,
				})
				return nil
			})
		if err != nil {
			return nil, fmt.Errorf("entities csv: %w", err)
		}
	}

	if relationships != nil {
		err := readCSV(relationships, []string{"type", "source", "target"},
			[]string{"dependency_mode", "criticality", "substitutability", "failover_time"},
			func(line int, col map[string]string, attrs map[string]any) error {
				spec := RelationshipSpec{
					Type: col["type"], Source: col["source"], Target: col["target"],
					DependencyMode: col["dependency_mode"], Criticality: col["criticality"],
					Substitutability: col["substitutability"], Attributes: attrs,
				}
				if raw := col["failover_time"]; raw != "" {
					d, err := ParseDuration(raw)
					if err != nil {
						return fmt.Errorf("line %d: failover_time: %w", line, err)
					}
					spec.FailoverTime = &d
				}
				doc.Relationships = append(doc.Relationships, spec)
				return nil
			})
		if err != nil {
			return nil, fmt.Errorf("relationships csv: %w", err)
		}
	}

	doc.Normalize()
	return doc, nil
}

func readCSV(r io.Reader, required, optional []string, row func(line int, col map[string]string, attrs map[string]any) error) error {
	reader := csv.NewReader(r)
	reader.TrimLeadingSpace = true

	header, err := reader.Read()
	if errors.Is(err, io.EOF) {
		return errors.New("file is empty")
	}
	if err != nil {
		return err
	}

	allowed := make(map[string]struct{}, len(required)+len(optional))
	for _, name := range append(append([]string{}, required...), optional...) {
		allowed[name] = struct{}{}
	}
	seen := make(map[string]struct{}, len(header))
	for i, name := range header {
		name = strings.TrimSpace(strings.TrimPrefix(name, "\xef\xbb\xbf"))
		header[i] = name
		if _, dup := seen[name]; dup {
			return fmt.Errorf("duplicate column %q", name)
		}
		seen[name] = struct{}{}
		if _, ok := allowed[name]; ok {
			continue
		}
		if strings.HasPrefix(name, attributePrefix) && len(name) > len(attributePrefix) {
			continue
		}
		return fmt.Errorf("unknown column %q", name)
	}
	for _, name := range required {
		if _, ok := seen[name]; !ok {
			return fmt.Errorf("missing required column %q", name)
		}
	}

	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		line, _ := reader.FieldPos(0)
		col := make(map[string]string, len(allowed))
		attrs := map[string]any{}
		for i, value := range record {
			value = strings.TrimSpace(value)
			if name, isAttr := strings.CutPrefix(header[i], attributePrefix); isAttr {
				if value != "" {
					attrs[name] = value
				}
				continue
			}
			col[header[i]] = value
		}
		if err := row(line, col, attrs); err != nil {
			return err
		}
	}
}
