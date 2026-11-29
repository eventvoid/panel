package docker

import (
	"fmt"
	"slices"

	"go.yaml.in/yaml/v3"
)

func yamlField(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

func yamlString(value string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
}

func yamlAdd(n *yaml.Node, key string, value *yaml.Node) {
	n.Content = append(n.Content, yamlString(key), value)
}

func EditStackNetworks(compose, stack, service string, add, remove []Network) (string, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(compose), &doc); err != nil || len(doc.Content) != 1 {
		return "", fmt.Errorf("invalid Compose YAML")
	}
	root := doc.Content[0]
	attached, err := composeServiceNetworks(root, service)
	if err != nil {
		return "", err
	}
	definitions, err := composeNetworkDefinitions(root)
	if err != nil {
		return "", err
	}
	edit := stackNetworkEdit{stack: stack, attached: attached, definitions: definitions}
	if err := edit.apply(add, remove); err != nil {
		return "", err
	}
	data, err := yaml.Marshal(&doc)
	return string(data), err
}

func composeServiceNetworks(root *yaml.Node, service string) (*yaml.Node, error) {
	svc := yamlField(yamlField(root, "services"), service)
	if svc == nil || svc.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("open the Compose editor to change networks for %s", service)
	}
	attached := yamlField(svc, "networks")
	if attached == nil {
		if yamlField(svc, "<<") != nil || yamlField(svc, "extends") != nil || yamlField(svc, "network_mode") != nil {
			return nil, fmt.Errorf("open the Compose editor to change inherited networks or network_mode")
		}
		attached = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		yamlAdd(svc, "networks", attached)
	} else if attached.Kind != yaml.SequenceNode && attached.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("open the Compose editor to change this networks declaration")
	}
	if attached.Anchor != "" || svc.Anchor != "" {
		return nil, fmt.Errorf("open the Compose editor to change a shared YAML anchor")
	}
	return attached, nil
}

func composeNetworkDefinitions(root *yaml.Node) (*yaml.Node, error) {
	definitions := yamlField(root, "networks")
	if definitions == nil {
		definitions = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		yamlAdd(root, "networks", definitions)
	}
	if definitions.Kind != yaml.MappingNode || definitions.Anchor != "" || yamlField(definitions, "<<") != nil {
		return nil, fmt.Errorf("open the Compose editor to change shared network definitions")
	}
	return definitions, nil
}

type stackNetworkEdit struct {
	stack                 string
	attached, definitions *yaml.Node
}

func (e stackNetworkEdit) apply(add, remove []Network) error {
	if len(e.attached.Content) == 0 {
		e.appendNetwork("default")
	}
	for _, n := range remove {
		if !e.removeNetwork(n.Name) {
			return fmt.Errorf("open the Compose editor to remove %s", n.Name)
		}
	}
	for _, n := range add {
		if err := e.addNetwork(n); err != nil {
			return err
		}
	}
	if len(e.attached.Content) == 0 {
		if slices.ContainsFunc(remove, func(n Network) bool { return n.Name == e.networkName("default") }) {
			return fmt.Errorf("connect another network before removing the default Compose network")
		}
		e.appendNetwork("default")
	}
	return nil
}

func (e stackNetworkEdit) removeNetwork(name string) bool {
	step := 1
	if e.attached.Kind == yaml.MappingNode {
		step = 2
	}
	for i := 0; i < len(e.attached.Content); i += step {
		if e.networkName(e.attached.Content[i].Value) == name {
			e.attached.Content = slices.Delete(e.attached.Content, i, i+step)
			return true
		}
	}
	return false
}

func (e stackNetworkEdit) addNetwork(n Network) error {
	key := ""
	for i := 0; i < len(e.definitions.Content); i += 2 {
		candidate := e.definitions.Content[i].Value
		if e.networkName(candidate) == n.Name {
			key = candidate
			break
		}
	}
	if key == "" && n.Name == e.stack+"_default" && n.Stack == e.stack {
		key = "default"
	}
	if key == "" {
		if n.Stack != "" {
			return fmt.Errorf("open the Compose editor to select network %s", n.Name)
		}
		key = n.Name
		for yamlField(e.definitions, key) != nil || key == "default" {
			key += "_external"
		}
		def := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		yamlAdd(def, "external", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"})
		yamlAdd(def, "name", yamlString(n.Name))
		yamlAdd(e.definitions, key, def)
	}
	e.appendNetwork(key)
	return nil
}

func (e stackNetworkEdit) networkName(key string) string {
	def := yamlField(e.definitions, key)
	if name := yamlField(def, "name"); name != nil {
		return name.Value
	}
	if ext := yamlField(def, "external"); ext != nil {
		if name := yamlField(ext, "name"); name != nil {
			return name.Value
		}
		if ext.Value == "true" {
			return key
		}
	}
	return e.stack + "_" + key
}

func (e stackNetworkEdit) appendNetwork(key string) {
	if e.attached.Kind == yaml.MappingNode {
		yamlAdd(e.attached, key, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"})
		return
	}
	e.attached.Content = append(e.attached.Content, yamlString(key))
}
