package config

import (
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"getspin/internal/domain"
)

const notMapping = "must be a set of keys and values"

// reader turns YAML nodes into values, recording every problem instead of stopping.
type reader struct {
	issues *domain.Issues
}

// section is one YAML mapping.
type section struct {
	*reader
	path   string
	values map[string]*yaml.Node
}

// mapping reads node as a mapping. When keys are given, any other key is a problem.
func (r *reader) mapping(path string, node *yaml.Node, keys ...string) section {
	s := section{reader: r, path: path, values: map[string]*yaml.Node{}}
	node = resolve(node)
	if node.Kind != yaml.MappingNode {
		r.issues.Check(false, path, notMapping)
		return s
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key := node.Content[i].Value
		_, duplicate := s.values[key]
		r.issues.Check(!duplicate, s.at(key), "is given more than once")
		// Reported at the section, because the key itself has no meaning.
		r.issues.Check(len(keys) == 0 || slices.Contains(keys, key), path, "has an unknown key: "+key)
		s.values[key] = node.Content[i+1]
	}
	return s
}

func (s section) at(key string) string { return strings.TrimPrefix(s.path+"."+key, ".") }

// child reads a nested mapping. A missing one is empty; validation reports what it lacks.
func (s section) child(key string, keys ...string) section {
	node, ok := s.values[key]
	if !ok {
		return section{reader: s.reader, path: s.at(key)}
	}
	return s.mapping(s.at(key), node, keys...)
}

func (s section) text(key string, into *string) {
	if node, ok := s.values[key]; ok {
		node = resolve(node)
		isText := node.Kind == yaml.ScalarNode && node.ShortTag() == "!!str"
		s.issues.Check(isText, s.at(key), "must be text; put it in quotes")
		if isText {
			*into = node.Value
		}
	}
}

func (s section) texts(key string, into *[]string) {
	node, ok := s.values[key]
	if !ok {
		return
	}
	node = resolve(node)
	s.issues.Check(node.Kind == yaml.SequenceNode, s.at(key), "must be a list")
	if node.Kind != yaml.SequenceNode {
		return
	}
	for _, item := range node.Content {
		item = resolve(item)
		isText := item.Kind == yaml.ScalarNode && item.ShortTag() == "!!str"
		s.issues.Check(isText, s.at(key), "must contain only text")
		if isText {
			*into = append(*into, item.Value)
		}
	}
}

func (s section) integer(key string, into *int) {
	if node, ok := s.values[key]; ok {
		node = resolve(node)
		isInteger := node.Kind == yaml.ScalarNode && node.ShortTag() == "!!int" && node.Decode(into) == nil
		s.issues.Check(isInteger, s.at(key), "must be a whole number")
	}
}

// resolve follows an alias. The schema has a fixed depth, so aliases cannot expand
// without limit.
func resolve(node *yaml.Node) *yaml.Node {
	if node.Kind == yaml.AliasNode {
		return node.Alias
	}
	return node
}

// coveredByParent reports whether a section containing path could not be read at all.
func coveredByParent(issues domain.Issues, path string) bool {
	return slices.ContainsFunc(issues, func(i domain.Issue) bool {
		return i.Message == notMapping && (i.Path == "" || strings.HasPrefix(path, i.Path+"."))
	})
}
