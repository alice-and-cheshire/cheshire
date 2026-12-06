package llm

import (
	"encoding/json"
	"strings"

	"google.golang.org/genai"
)

// parameters returns the JSON schema of a declaration: function tools and MCP
// tools carry ParametersJsonSchema, a genai.Schema needs its upper-case type
// names lowered.
func parameters(fn *genai.FunctionDeclaration) (map[string]any, error) {
	src := fn.ParametersJsonSchema
	if fn.Parameters != nil {
		src = fn.Parameters
	}
	schema := map[string]any{}
	if src != nil {
		raw, err := json.Marshal(src)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &schema); err != nil {
			return nil, err
		}
		if fn.Parameters != nil {
			lowerTypes(schema)
		}
	}
	if schema == nil {
		schema = map[string]any{}
	}
	if _, ok := schema["type"]; !ok {
		schema["type"] = "object"
	}
	if _, ok := schema["properties"]; !ok {
		schema["properties"] = map[string]any{}
	}
	return schema, nil
}

func lowerTypes(v any) {
	switch v := v.(type) {
	case map[string]any:
		for k, val := range v {
			if s, ok := val.(string); ok && k == "type" {
				v[k] = strings.ToLower(s)
				continue
			}
			lowerTypes(val)
		}
	case []any:
		for _, val := range v {
			lowerTypes(val)
		}
	}
}
