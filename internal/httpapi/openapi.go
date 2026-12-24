package httpapi

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"time"
)

var openAPIEnums = map[string][]string{
	"InstanceKind":      {string(InstanceServer), string(InstanceClient)},
	"PeerKind":          {string(PeerServer), string(PeerClient)},
	"TransportProtocol": {string(ProtocolTCP), string(ProtocolUDP)},
	"Reachability":      {string(ReachabilityUnknown), string(ReachabilityReachable), string(ReachabilityUnreachable)},
	"ConnectionState":   {string(ConnectionConnected), string(ConnectionConnecting), string(ConnectionReconnecting), string(ConnectionDisconnected)},
}

type schemaBuilder struct {
	schemas map[string]any
}

func (b *schemaBuilder) addType(t reflect.Type) any {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	if t == reflect.TypeOf(time.Time{}) {
		return map[string]any{"type": "string", "format": "date-time"}
	}

	if t.PkgPath() != "" && t.PkgPath() != "github.com/zeront4e/umbralink/internal/httpapi" {
		return map[string]any{}
	}

	if vals, ok := openAPIEnums[t.Name()]; ok {
		return map[string]any{"type": "string", "enum": vals}
	}

	if t.Name() != "" && t.Kind() == reflect.Struct {
		name := t.Name()

		if _, exists := b.schemas[name]; !exists {
			// Reserve before descending so a recursive type terminates.
			b.schemas[name] = map[string]any{"type": "object"}

			b.schemas[name] = b.structSchema(t)
		}

		return map[string]any{"$ref": "#/components/schemas/" + name}
	}

	switch t.Kind() {
	case reflect.Struct:
		return b.structSchema(t)
	case reflect.Slice, reflect.Array:
		return map[string]any{"type": "array", "items": b.addType(t.Elem())}
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return map[string]any{"type": "integer", "format": "int64"}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer", "format": "int64", "minimum": 0}
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number", "format": "double"}
	default:
		return map[string]any{}
	}
}

func (b *schemaBuilder) structSchema(t reflect.Type) map[string]any {
	props := make(map[string]any)

	required := make([]string, 0, t.NumField())

	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)

		if f.PkgPath != "" {
			continue
		}

		tag := f.Tag.Get("json")

		name, opts, _ := strings.Cut(tag, ",")

		if name == "-" {
			continue
		}

		if name == "" {
			name = f.Name
		}

		prop := b.addType(f.Type)

		if doc := f.Tag.Get("doc"); doc != "" {
			if m, ok := prop.(map[string]any); ok {
				if _, isRef := m["$ref"]; !isRef {
					copyM := make(map[string]any, len(m)+1)

					for k, v := range m {
						copyM[k] = v
					}

					copyM["description"] = doc

					prop = copyM
				}
			}
		}

		props[name] = prop

		if !strings.Contains(","+opts+",", ",omitempty,") {
			required = append(required, name)
		}
	}

	out := map[string]any{"type": "object", "properties": props}

	if len(required) > 0 {
		out["required"] = required
	}

	return out
}

func errorResponse(desc string) map[string]any {
	return map[string]any{
		"description": desc,
		"content": map[string]any{
			"application/problem+json": map[string]any{
				"schema": map[string]any{"$ref": "#/components/schemas/Problem"},
			},
		},
	}
}

// OpenAPI builds the OpenAPI 3.0 document for the registry. It is generated
// from the same Go request/response types the runtime decodes and encodes.
func OpenAPI(reg *Registry, apiVersion string) map[string]any {
	b := &schemaBuilder{schemas: make(map[string]any)}

	paths := make(map[string]any)

	b.addType(reflect.TypeOf(Problem{}))

	for _, info := range reg.Actions() {
		a := reg.Lookup(info.Name)

		op := map[string]any{
			"operationId": info.Name,
			"summary":     info.Summary,
			"tags":        []string{"actions"},
			"security":    []map[string][]string{{"bearerAuth": {}}},
			"responses":   map[string]any{},
		}

		if info.Notes != "" {
			op["description"] = info.Notes
		}

		if info.RequestType != nil && !isEmptyStruct(info.RequestType) {
			body := map[string]any{
				"required": !a.allowEmptyBody,
				"content": map[string]any{
					"application/json": map[string]any{
						"schema": b.addType(info.RequestType),
					},
				},
			}

			op["requestBody"] = body
		}

		responses := op["responses"].(map[string]any)

		if info.SuccessStatus == http.StatusNoContent {
			responses["204"] = map[string]any{"description": "The action succeeded and returns no content."}
		} else {
			responses[statusString(info.SuccessStatus)] = map[string]any{
				"description": "The action succeeded.",
				"content": map[string]any{
					"application/json": map[string]any{
						"schema": b.addType(info.ResponseType),
					},
				},
			}
		}

		responses["400"] = errorResponse("Malformed JSON, unknown fields or an invalid request body.")

		responses["401"] = errorResponse("Missing, malformed, invalid or revoked bearer token.")

		responses["404"] = errorResponse("Authenticated request for an action that does not exist.")

		responses["405"] = errorResponse("The action path was called with a method other than POST.")

		responses["409"] = errorResponse("The request conflicts with the current state.")

		responses["413"] = errorResponse("The request body is larger than the API limit.")

		responses["415"] = errorResponse("A non-empty body was sent without Content-Type: application/json.")

		responses["422"] = errorResponse("The request was valid JSON but failed action-specific validation.")

		responses["500"] = errorResponse("The action failed unexpectedly. Details are in the instance log.")

		responses["503"] = errorResponse("The action's dependency is temporarily unavailable.")

		paths[info.Path] = map[string]any{"post": op}
	}

	return map[string]any{
		"openapi": "3.0.3",
		"info": map[string]any{
			"title":   "umbralink HTTP API",
			"version": apiVersion,
			"description": "Local action API exposed by an umbralink server or GUI client. " +
				"All actions are POST endpoints. Create an access token in the instance's UI " +
				"(server web UI or client Settings), then use Authorize below with that bearer token.",
		},
		"paths": paths,
		"components": map[string]any{
			"schemas": b.schemas,
			"securitySchemes": map[string]any{
				"bearerAuth": map[string]any{
					"type":         "http",
					"scheme":       "bearer",
					"bearerFormat": "opaque access token",
				},
			},
		},
	}
}

func statusString(status int) string {
	const digits = "0123456789"

	if status == 0 {
		return "200"
	}

	var buf [3]byte

	i := len(buf)

	for status > 0 {
		i--

		buf[i] = digits[status%10]

		status /= 10
	}

	return string(buf[i:])
}

// OpenAPIJSON renders the document consumed by Swagger UI.
func OpenAPIJSON(reg *Registry, apiVersion string) ([]byte, error) {
	return json.MarshalIndent(OpenAPI(reg, apiVersion), "", "  ")
}
