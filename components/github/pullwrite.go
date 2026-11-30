package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"kern/v4/index"
)

// The named JSON shapes of the pull request verbs' requests; both answer
// WrittenShape.
const (
	PullCreateShape = "github.pull-create"
	PullUpdateShape = "github.pull-update"
)

// NewPull is what the verb pull-create asks: the repository, the branch to
// merge (head) and the branch to merge into (base), the pull request's title
// and body as they stand, and whether it opens as a draft.
type NewPull struct {
	Owner string `json:"owner"`
	Repo  string `json:"repo"`
	Head  string `json:"head"`
	Base  string `json:"base"`
	Title string `json:"title"`
	Body  string `json:"body"`
	Draft bool   `json:"draft,omitempty"`
}

// PullEdit is what the verb pull-update asks: the pull request and its new
// title, its new body or both; a field left out stays as it stands.
type PullEdit struct {
	Owner  string  `json:"owner"`
	Repo   string  `json:"repo"`
	Number int     `json:"number"`
	Title  *string `json:"title,omitempty"`
	Body   *string `json:"body,omitempty"`
}

// pullParts are the verbs that open and update a pull request.
func (g *GitHub) pullParts() []index.Part {
	return []index.Part{
		index.JSONVerb("pull-create", "Opens a pull request from head into base, its title and body as they stand, through the backend: REST on the token and the proxy, the session's create_pull_request on the relay.", PullCreateShape, WrittenShape,
			func(ctx context.Context, req map[string]any) (Written, error) {
				var a NewPull
				if err := decodeStrict(req, &a); err != nil {
					return Written{}, fmt.Errorf("github pull-create: %w", err)
				}
				return g.createPull(ctx, a)
			}),
		index.JSONVerb("pull-update", "Updates a pull request's title, body or both as they stand, through the backend: REST on the token and the proxy, the session's update_pull_request on the relay.", PullUpdateShape, WrittenShape,
			func(ctx context.Context, req map[string]any) (Written, error) {
				var a PullEdit
				if err := decodeStrict(req, &a); err != nil {
					return Written{}, fmt.Errorf("github pull-update: %w", err)
				}
				return g.updatePull(ctx, a)
			}),
	}
}

// createPull opens a pull request through the backend.
func (g *GitHub) createPull(ctx context.Context, a NewPull) (Written, error) {
	if a.Owner == "" || a.Repo == "" || a.Head == "" || a.Base == "" || strings.TrimSpace(a.Title) == "" {
		return Written{}, fmt.Errorf("github pull-create: a pull request names the owner, the repository, its head, its base and a title, not %+v", a)
	}
	g.mu.Lock()
	backend, rest := g.backend, g.rest
	g.mu.Unlock()
	w := Written{Repo: repoOf(a.Owner, a.Repo), Via: backend}
	switch backend {
	case Token, Proxy:
		payload := map[string]any{"title": a.Title, "head": a.Head, "base": a.Base, "body": a.Body}
		if a.Draft {
			payload["draft"] = true
		}
		data, err := rest.post(repoPath(a.Owner, a.Repo)+"/pulls", payload)
		if err != nil {
			return Written{}, fmt.Errorf("github pull-create: %w", err)
		}
		w.Data = data
	case Relay:
		input := map[string]any{"owner": a.Owner, "repo": a.Repo, "title": a.Title, "head": a.Head, "base": a.Base, "body": a.Body}
		if a.Draft {
			input["draft"] = true
		}
		s, err := g.step(ctx, StepAsk{Tool: "create_pull_request", Input: input, Note: fmt.Sprintf("open the pull request %q from %s into %s in %s/%s", a.Title, a.Head, a.Base, a.Owner, a.Repo)})
		if err != nil {
			return Written{}, fmt.Errorf("github pull-create: %w", err)
		}
		w.Data = s.Data
	default:
		return Written{}, errors.New("github pull-create: the component has not started")
	}
	w.Read = g.o.Clock.Now().UTC()
	w.Number, w.URL = filed(w.Data)
	return w, nil
}

// updatePull updates a pull request's title, body or both through the
// backend.
func (g *GitHub) updatePull(ctx context.Context, a PullEdit) (Written, error) {
	if a.Owner == "" || a.Repo == "" || a.Number <= 0 || (a.Title == nil && a.Body == nil) {
		return Written{}, fmt.Errorf("github pull-update: an update names the owner, the repository, a number above 0 and a title or a body, not %s", describeEdit(a))
	}
	if a.Title != nil && strings.TrimSpace(*a.Title) == "" {
		return Written{}, fmt.Errorf("github pull-update: a pull request's title is never empty, not in %s", describeEdit(a))
	}
	g.mu.Lock()
	backend, rest := g.backend, g.rest
	g.mu.Unlock()
	w := Written{Repo: repoOf(a.Owner, a.Repo), Number: a.Number, Via: backend}
	payload := map[string]any{}
	if a.Title != nil {
		payload["title"] = *a.Title
	}
	if a.Body != nil {
		payload["body"] = *a.Body
	}
	switch backend {
	case Token, Proxy:
		data, err := rest.send(http.MethodPatch, fmt.Sprintf("%s/pulls/%d", repoPath(a.Owner, a.Repo), a.Number), payload)
		if err != nil {
			return Written{}, fmt.Errorf("github pull-update: %w", err)
		}
		w.Data = data
	case Relay:
		input := map[string]any{"owner": a.Owner, "repo": a.Repo, "pullNumber": a.Number}
		for k, v := range payload {
			input[k] = v
		}
		s, err := g.step(ctx, StepAsk{Tool: "update_pull_request", Input: input, Note: fmt.Sprintf("update pull request %s/%s#%d", a.Owner, a.Repo, a.Number)})
		if err != nil {
			return Written{}, fmt.Errorf("github pull-update: %w", err)
		}
		w.Data = s.Data
	default:
		return Written{}, errors.New("github pull-update: the component has not started")
	}
	w.Read = g.o.Clock.Now().UTC()
	_, w.URL = filed(w.Data)
	return w, nil
}

// describeEdit names an update's fields, its title and body by whether it
// sets them, never their text.
func describeEdit(a PullEdit) string {
	return fmt.Sprintf("{owner %q, repo %q, number %d, title set %t, body set %t}", a.Owner, a.Repo, a.Number, a.Title != nil, a.Body != nil)
}
