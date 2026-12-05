package agentserverapi

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/skycoin/skycoin-cx-agents/jsoncodec-go"
)

// Route is one operation of the API, a method and a path pattern in the
// form of net/http.ServeMux.
type Route struct {
	Method string
	Path   string
}

// Pattern is the ServeMux pattern of the route.
func (r Route) Pattern() string {
	return r.Method + " " + r.Path
}

// The routes of the API. The server registers exactly these, and the
// client calls only these.
var (
	RouteServerShow    = Route{"GET", "/v1/server"}
	RouteBackendList   = Route{"GET", "/v1/backends"}
	RouteSandboxCreate = Route{"POST", "/v1/sandboxes"}
	RouteSandboxList   = Route{"GET", "/v1/sandboxes"}
	RouteSandboxShow   = Route{"GET", "/v1/sandboxes/{name}"}
	RouteSandboxDelete = Route{"DELETE", "/v1/sandboxes/{name}"}
	RouteFileList      = Route{"GET", "/v1/sandboxes/{name}/files"}
	RouteFileRead      = Route{"GET", "/v1/sandboxes/{name}/files/{path...}"}
	RouteFileWrite     = Route{"PUT", "/v1/sandboxes/{name}/files/{path...}"}
	RouteFileDelete    = Route{"DELETE", "/v1/sandboxes/{name}/files/{path...}"}
	RouteAgentList     = Route{"GET", "/v1/agents"}
	RouteAgentShow     = Route{"GET", "/v1/agents/{name}"}
)

// Client calls the API of one server with one token.
type Client struct {
	Base  string
	Token string
	HTTP  *http.Client
	// Context, when set, bounds every request.
	Context context.Context
}

// ClientMake makes a client of the server at base, such as
// http://127.0.0.1:18090.
func ClientMake(base, token string) *Client {
	return &Client{Base: strings.TrimSuffix(base, "/"), Token: token, HTTP: http.DefaultClient}
}

// RoutePath fills the {name} parts of a route path in order. The last
// value of a {path...} part keeps its slashes, each segment escaped.
func RoutePath(route Route, values ...string) string {
	parts := strings.Split(route.Path, "/")
	next := 0
	for i, part := range parts {
		if !strings.HasPrefix(part, "{") {
			continue
		}
		partValue := ""
		if next < len(values) {
			partValue = values[next]
		}
		next++
		if strings.HasSuffix(part, "...}") {
			segments := strings.Split(strings.TrimPrefix(partValue, "/"), "/")
			for j := range segments {
				segments[j] = url.PathEscape(segments[j])
			}
			parts[i] = strings.Join(segments, "/")
			continue
		}
		parts[i] = url.PathEscape(partValue)
	}
	return strings.Join(parts, "/")
}

// Request is one API call.
type Request struct {
	Route       Route
	Values      []string
	Query       url.Values
	Body        io.Reader
	ContentType string
}

// Send sends a request and returns the response when its status is 2xx,
// or the API Error.
func (c *Client) Send(request Request) (*http.Response, error) {
	target := c.Base + RoutePath(request.Route, request.Values...)
	if len(request.Query) > 0 {
		target += "?" + request.Query.Encode()
	}
	ctx := c.Context
	if ctx == nil {
		ctx = context.Background()
	}
	httpRequest, err := http.NewRequestWithContext(ctx, request.Route.Method, target, request.Body)
	if err != nil {
		return nil, err
	}
	if request.ContentType != "" {
		httpRequest.Header.Set("Content-Type", request.ContentType)
	}
	httpRequest.Header.Set("Authorization", "Bearer "+c.Token)
	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	response, err := httpClient.Do(httpRequest)
	if err != nil {
		return nil, err
	}
	if response.StatusCode/100 == 2 {
		return response, nil
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	apiError := &Error{Status: response.StatusCode}
	if jsoncodec.Decode(body, apiError) != nil || apiError.Code == "" {
		apiError.Code = CodeServerFailed
		apiError.ErrorText = fmt.Sprintf("status %d: %s", response.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil, apiError
}

// call sends a JSON request body (when in is not nil) and decodes a JSON
// answer into out (when out is not nil).
func (c *Client) call(route Route, values []string, query url.Values, in jsoncodec.Writer, out jsoncodec.Reader) error {
	request := Request{Route: route, Values: values, Query: query}
	if in != nil {
		encoded, err := jsoncodec.Encode(in)
		if err != nil {
			return err
		}
		request.Body = bytes.NewReader(encoded)
		request.ContentType = "application/json"
	}
	response, err := c.Send(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if out == nil {
		_, err = io.Copy(io.Discard, response.Body)
		return err
	}
	return jsoncodec.StreamDecode(response.Body, out)
}

func (c *Client) ServerShow() (Server, error) {
	var out Server
	if err := c.call(RouteServerShow, nil, nil, nil, &out); err != nil {
		return out, err
	}
	return out, nil
}

func (c *Client) BackendList() ([]Backend, error) {
	var out []Backend
	if err := c.call(RouteBackendList, nil, nil, nil, listRead(&out)); err != nil {
		return out, err
	}
	return out, nil
}

func (c *Client) SandboxCreate(in SandboxCreate) (Sandbox, error) {
	var out Sandbox
	if err := c.call(RouteSandboxCreate, nil, nil, in, &out); err != nil {
		return out, err
	}
	return out, nil
}

func (c *Client) SandboxList() ([]Sandbox, error) {
	var out []Sandbox
	if err := c.call(RouteSandboxList, nil, nil, nil, listRead(&out)); err != nil {
		return out, err
	}
	return out, nil
}

func (c *Client) SandboxShow(sandboxName string) (Sandbox, error) {
	var out Sandbox
	if err := c.call(RouteSandboxShow, []string{sandboxName}, nil, nil, &out); err != nil {
		return out, err
	}
	return out, nil
}

func (c *Client) SandboxDelete(sandboxName string, force bool) (SandboxDeleted, error) {
	var out SandboxDeleted
	query := url.Values{}
	if force {
		query.Set("force", "1")
	}
	if err := c.call(RouteSandboxDelete, []string{sandboxName}, query, nil, &out); err != nil {
		return out, err
	}
	return out, nil
}

func (c *Client) FileList(sandbox, path string) ([]FileEntry, error) {
	var out []FileEntry
	query := url.Values{}
	if path != "" {
		query.Set("path", path)
	}
	if err := c.call(RouteFileList, []string{sandbox}, query, nil, listRead(&out)); err != nil {
		return out, err
	}
	return out, nil
}

func (c *Client) FileRead(sandbox, path string) ([]byte, error) {
	response, err := c.Send(Request{Route: RouteFileRead, Values: []string{sandbox, path}})
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	return io.ReadAll(response.Body)
}

func (c *Client) FileWrite(sandbox, path string, content []byte) (FileWritten, error) {
	var out FileWritten
	response, err := c.Send(Request{Route: RouteFileWrite, Values: []string{sandbox, path}, Body: bytes.NewReader(content), ContentType: "application/octet-stream"})
	if err != nil {
		return out, err
	}
	defer response.Body.Close()
	if err := jsoncodec.StreamDecode(response.Body, &out); err != nil {
		return out, err
	}
	return out, nil
}

func (c *Client) FileDelete(sandbox, path string) (Deleted, error) {
	var out Deleted
	if err := c.call(RouteFileDelete, []string{sandbox, path}, nil, nil, &out); err != nil {
		return out, err
	}
	return out, nil
}

func (c *Client) AgentList() ([]Agent, error) {
	var out []Agent
	if err := c.call(RouteAgentList, nil, nil, nil, listRead(&out)); err != nil {
		return out, err
	}
	return out, nil
}

func (c *Client) AgentShow(agentName string) (Agent, error) {
	var out Agent
	if err := c.call(RouteAgentShow, []string{agentName}, nil, nil, &out); err != nil {
		return out, err
	}
	return out, nil
}
