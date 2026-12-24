package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"sort"
	"strings"
)

// NoRequest is the request type of an action that takes no input.
type NoRequest struct{}

// NoResponse is the response type of an action that returns no data. Such an
// action must declare HTTP 204.
type NoResponse struct{}

// Problem is the RFC 9457 error body returned by every failed API call.
type Problem struct {
	Type   string       `json:"type" doc:"Problem type URI; about:blank when no more specific type is defined."`
	Title  string       `json:"title"`
	Status int          `json:"status"`
	Detail string       `json:"detail,omitempty"`
	Code   string       `json:"code" doc:"Stable machine-readable error code."`
	Errors []FieldError `json:"errors,omitempty"`
}

// FieldError describes why one request field was rejected.
type FieldError struct {
	Field  string `json:"field"`
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

// ProblemError is returned by action handlers to produce a controlled HTTP
// error response.
type ProblemError struct {
	Status int
	Code   string
	Title  string
	Detail string
	Errors []FieldError
}

func (e *ProblemError) Error() string { return e.Detail }

// BadRequest reports a syntactic request error (HTTP 400).
func BadRequest(code, detail string) *ProblemError {
	return &ProblemError{Status: http.StatusBadRequest, Code: code, Title: "Bad request", Detail: detail}
}

// Unprocessable reports a valid JSON request that fails action validation
// (HTTP 422).
func Unprocessable(code, detail string) *ProblemError {
	return &ProblemError{Status: http.StatusUnprocessableEntity, Code: code, Title: "Unprocessable request", Detail: detail}
}

// Conflict reports a request that conflicts with current state (HTTP 409).
func Conflict(code, detail string) *ProblemError {
	return &ProblemError{Status: http.StatusConflict, Code: code, Title: "Conflict", Detail: detail}
}

// Unavailable reports a dependency that is temporarily unavailable (HTTP 503).
func Unavailable(code, detail string) *ProblemError {
	return &ProblemError{Status: http.StatusServiceUnavailable, Code: code, Title: "Service unavailable", Detail: detail}
}

// ActionSpec is the typed definition of one action. Register turns it into a
// route, request decoder and OpenAPI operation at once, so the documentation
// cannot drift from what is served.
type ActionSpec[Req any, Resp any] struct {
	// Name is the kebab-case action name used after /api/v1/actions/.
	Name string
	// Summary is the required one-line purpose shown in Swagger.
	Summary string
	// Notes carries hints a caller needs (where to obtain a token, relevant
	// actions, special semantics). May be empty when there is nothing to add.
	Notes string
	// SuccessStatus is the HTTP status of a successful call. It defaults to
	// 200; 201 and 204 are also valid. A 204 action uses NoResponse.
	SuccessStatus int
	// AllowEmptyBody accepts an empty body for a non-empty request type and
	// passes the zero value. Empty structs always accept an empty body.
	AllowEmptyBody bool
	// Handle performs the action. It must not retain the request pointer.
	Handle func(ctx context.Context, req *Req) (*Resp, error)
}

type action struct {
	name           string
	method         string
	path           string
	summary        string
	notes          string
	successStatus  int
	requestType    reflect.Type
	responseType   reflect.Type
	allowEmptyBody bool
	invoke         func(ctx context.Context, body []byte, contentType string) (any, error)
}

// ActionInfo is the read-only metadata used by documentation and tests.
type ActionInfo struct {
	Name          string
	Method        string
	Path          string
	Summary       string
	Notes         string
	SuccessStatus int
	RequestType   reflect.Type
	ResponseType  reflect.Type
}

// Registry is the closed set of actions an API instance exposes.
type Registry struct {
	actions map[string]*action
}

// NewRegistry returns an empty action registry.
func NewRegistry() *Registry {
	return &Registry{actions: make(map[string]*action)}
}

var actionNameRe = func(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}

	for i, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || (r == '-' && i > 0 && i < len(s)-1) {
			continue
		}

		return false
	}

	return true
}

// Register adds a typed action. It panics on a malformed definition or a
// duplicate name; action definitions are compiled-in constants, so a bad one
// is a programming error caught by tests at startup.
func Register[Req any, Resp any](r *Registry, spec ActionSpec[Req, Resp]) {
	if !actionNameRe(spec.Name) {
		panic("httpapi: invalid action name " + spec.Name)
	}

	if strings.TrimSpace(spec.Summary) == "" {
		panic("httpapi: action " + spec.Name + " needs a summary")
	}

	if spec.Handle == nil {
		panic("httpapi: action " + spec.Name + " needs a handler")
	}

	if _, exists := r.actions[spec.Name]; exists {
		panic("httpapi: duplicate action " + spec.Name)
	}

	status := spec.SuccessStatus

	if status == 0 {
		status = http.StatusOK
	}

	reqType := reflect.TypeOf((*Req)(nil)).Elem()

	respType := reflect.TypeOf((*Resp)(nil)).Elem()

	allowEmpty := spec.AllowEmptyBody || isEmptyStruct(reqType)

	switch status {
	case http.StatusOK, http.StatusCreated:
		if respType == reflect.TypeOf(NoResponse{}) {
			panic("httpapi: action " + spec.Name + " returns no data; use status 204")
		}
	case http.StatusNoContent:
		if respType != reflect.TypeOf(NoResponse{}) {
			panic("httpapi: action " + spec.Name + " uses 204 but has a response type")
		}
	default:
		panic("httpapi: action " + spec.Name + " has unsupported success status")
	}

	a := &action{
		name:           spec.Name,
		method:         http.MethodPost,
		path:           ActionPath(spec.Name),
		summary:        spec.Summary,
		notes:          spec.Notes,
		successStatus:  status,
		requestType:    reqType,
		responseType:   respType,
		allowEmptyBody: allowEmpty,
	}

	a.invoke = func(ctx context.Context, body []byte, contentType string) (any, error) {
		var req Req

		if err := decodeRequest(body, contentType, allowEmpty, &req); err != nil {
			return nil, err
		}

		resp, err := spec.Handle(ctx, &req)

		if err != nil {
			return nil, err
		}

		if status == http.StatusNoContent {
			return nil, nil
		}

		if resp == nil {
			return nil, errors.New("action " + spec.Name + " returned a nil response")
		}

		return resp, nil
	}

	r.actions[spec.Name] = a
}

func isEmptyStruct(t reflect.Type) bool {
	return t.Kind() == reflect.Struct && t.NumField() == 0
}

// ActionPath returns the public path of an action.
func ActionPath(name string) string {
	return "/api/v1/actions/" + name
}

// Lookup returns the action with the given name, or nil.
func (r *Registry) Lookup(name string) *action {
	return r.actions[name]
}

// Actions returns metadata for every registered action in name order.
func (r *Registry) Actions() []ActionInfo {
	out := make([]ActionInfo, 0, len(r.actions))

	for _, a := range r.actions {
		out = append(out, ActionInfo{
			Name:          a.name,
			Method:        a.method,
			Path:          a.path,
			Summary:       a.summary,
			Notes:         a.notes,
			SuccessStatus: a.successStatus,
			RequestType:   a.requestType,
			ResponseType:  a.responseType,
		})
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out
}

// decodeRequest strictly decodes an optional JSON object into dst. Unknown
// fields, trailing data, non-object values and a wrong media type are
// rejected instead of silently ignored.
func decodeRequest(body []byte, contentType string, allowEmpty bool, dst any) error {
	trimmed := bytes.TrimSpace(body)

	if len(trimmed) == 0 {
		if allowEmpty {
			return nil
		}

		return BadRequest("request_body_required", "this action requires a JSON request body")
	}

	if trimmed[0] != '{' {
		return BadRequest("invalid_json", "the request body must be a JSON object")
	}

	if !isJSONContentType(contentType) {
		return &ProblemError{
			Status: http.StatusUnsupportedMediaType,
			Code:   "unsupported_media_type",
			Title:  "Unsupported media type",
			Detail: "send the request body with Content-Type: application/json",
		}
	}

	dec := json.NewDecoder(bytes.NewReader(trimmed))

	dec.DisallowUnknownFields()

	if err := dec.Decode(dst); err != nil {
		var syntax *json.SyntaxError

		if errors.As(err, &syntax) {
			return BadRequest("invalid_json", "the request body is not valid JSON")
		}

		return BadRequest("invalid_request", "request body does not match the action's schema: "+err.Error())
	}

	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return BadRequest("invalid_json", "the request body must contain exactly one JSON object")
	}

	return nil
}

func isJSONContentType(contentType string) bool {
	ct := strings.ToLower(strings.TrimSpace(contentType))

	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}

	return ct == "application/json"
}

func writeProblem(w http.ResponseWriter, pe *ProblemError) {
	p := Problem{
		Type:   "about:blank",
		Title:  pe.Title,
		Status: pe.Status,
		Detail: pe.Detail,
		Code:   pe.Code,
		Errors: pe.Errors,
	}

	if p.Title == "" {
		p.Title = http.StatusText(pe.Status)
	}

	w.Header().Set("Content-Type", "application/problem+json")

	w.WriteHeader(pe.Status)

	_ = json.NewEncoder(w).Encode(p)
}

func problemForStatus(status int, code, detail string) *ProblemError {
	return &ProblemError{Status: status, Code: code, Title: http.StatusText(status), Detail: detail}
}

func actionMissingError(name string) error {
	return problemForStatus(http.StatusNotFound, "unknown_action", fmt.Sprintf("no action named %q is registered", name))
}
