package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"kern/v4/index"
)

// The named JSON shapes of the pull request verbs' requests; both answer
// WrittenShape.
const (
	PullCreateShape = "github.pull-create"
	PullUpdateShape = "github.pull-update"
)

// NewPull is what the verb pull-create asks: the repository, the branch to
// merge (head) and the branch to merge into (base), whether it opens as a
// draft, and a filled template, as the application's template component
// made it; never a title or a body, which the template component answers
// for it.
type NewPull struct {
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Head   string `json:"head"`
	Base   string `json:"base"`
	Draft  bool   `json:"draft,omitempty"`
	Filled any    `json:"filled"`
	// Title is no longer taken: a request that sets it is refused.
	//
	// Deprecated: use Filled.
	Title string `json:"title"`
	// Body is no longer taken: a request that sets it is refused.
	//
	// Deprecated: use Filled.
	Body string `json:"body"`
}

// PullEdit is what the verb pull-update asks: the pull request and a filled
// template, whose document becomes its body and whose title, where the
// template answers one, its title; never a title or a body.
type PullEdit struct {
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	Filled any    `json:"filled"`
	// Title is no longer taken: a request that sets it is refused.
	//
	// Deprecated: use Filled.
	Title *string `json:"title,omitempty"`
	// Body is no longer taken: a request that sets it is refused.
	//
	// Deprecated: use Filled.
	Body *string `json:"body,omitempty"`
}

// pullParts are the verbs that open and update a pull request.
func (g *GitHub) pullParts() []index.Part {
	return []index.Part{
		index.JSONVerb("pull-create", "Opens a pull request from head into base from a filled template: asks the application's template component whether it accepts it, and opens it with the title and the document it answers as they stand, through the backend: REST on the token and the proxy, the session's create_pull_request on the relay; a value it refuses reaches GitHub not at all.", PullCreateShape, WrittenShape,
			func(ctx context.Context, req map[string]any) (Written, error) {
				var a NewPull
				if err := pullStrict(req, &a); err != nil {
					return Written{}, fmt.Errorf("github pull-create: %w", err)
				}
				return g.createPull(ctx, a)
			}),
		index.JSONVerb("pull-update", "Updates a pull request from a filled template: asks the application's template component whether it accepts it, and sets the document it answers as the body, and its title where it answers one, as they stand, through the backend: REST on the token and the proxy, the session's update_pull_request on the relay; a value it refuses reaches GitHub not at all.", PullUpdateShape, WrittenShape,
			func(ctx context.Context, req map[string]any) (Written, error) {
				var a PullEdit
				if err := pullStrict(req, &a); err != nil {
					return Written{}, fmt.Errorf("github pull-update: %w", err)
				}
				return g.updatePull(ctx, a)
			}),
	}
}

// pullStrict decodes a pull verb's request into a as strict does, and
// refuses a request that sets title or body, the names NewPull and PullEdit
// keep only until kern's next major: a pull request's title and body are
// what the template component answers for filled.
func pullStrict(req map[string]any, a any) error {
	for _, key := range []string{"title", "body"} {
		if _, ok := req[key]; ok {
			return fmt.Errorf("the request sets %q, free text a write never carries: pass the filled template as filled, and the template component answers the title and the body", key)
		}
	}
	return strict(req, a)
}

// createPull opens a pull request from a filled template the template
// component accepts, its title and document as they stand, through the
// backend.
func (g *GitHub) createPull(ctx context.Context, a NewPull) (Written, error) {
	if a.Owner == "" || a.Repo == "" || a.Head == "" || a.Base == "" {
		return Written{}, fmt.Errorf("github pull-create: a pull request names the owner, the repository, its head and its base, not %s", describePull(a))
	}
	accepted, err := g.accept(ctx, "pull-create", a.Filled, true)
	if err != nil {
		return Written{}, err
	}
	title, body := *accepted.Title, accepted.Document
	g.mu.Lock()
	backend, rest := g.backend, g.rest
	g.mu.Unlock()
	w := Written{Repo: repoOf(a.Owner, a.Repo), Via: backend}
	switch backend {
	case Token, Proxy:
		payload := map[string]any{"title": title, "head": a.Head, "base": a.Base, "body": body}
		if a.Draft {
			payload["draft"] = true
		}
		data, err := rest.post(repoPath(a.Owner, a.Repo)+"/pulls", payload)
		if err != nil {
			return Written{}, fmt.Errorf("github pull-create: %w", err)
		}
		w.Data = data
	case Relay:
		input := map[string]any{"owner": a.Owner, "repo": a.Repo, "title": title, "head": a.Head, "base": a.Base, "body": body}
		if a.Draft {
			input["draft"] = true
		}
		s, err := g.step(ctx, StepAsk{Tool: "create_pull_request", Input: input, Note: fmt.Sprintf("open the pull request %q from %s into %s in %s/%s, from template %s", title, a.Head, a.Base, a.Owner, a.Repo, accepted.Template)})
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

// updatePull updates a pull request from a filled template the template
// component accepts: its document becomes the body and its title, where it
// answers one, the title, as they stand, through the backend.
func (g *GitHub) updatePull(ctx context.Context, a PullEdit) (Written, error) {
	if a.Owner == "" || a.Repo == "" || a.Number <= 0 {
		return Written{}, fmt.Errorf("github pull-update: an update names the owner, the repository and a number above 0, not {owner %q, repo %q, number %d}", a.Owner, a.Repo, a.Number)
	}
	accepted, err := g.accept(ctx, "pull-update", a.Filled, false)
	if err != nil {
		return Written{}, err
	}
	g.mu.Lock()
	backend, rest := g.backend, g.rest
	g.mu.Unlock()
	w := Written{Repo: repoOf(a.Owner, a.Repo), Number: a.Number, Via: backend}
	payload := map[string]any{"body": accepted.Document}
	if accepted.Title != nil && *accepted.Title != "" {
		payload["title"] = *accepted.Title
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
		s, err := g.step(ctx, StepAsk{Tool: "update_pull_request", Input: input, Note: fmt.Sprintf("update pull request %s/%s#%d, from template %s", a.Owner, a.Repo, a.Number, accepted.Template)})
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

// describePull names a pull request's repository and branches, never its
// filled template.
func describePull(a NewPull) string {
	return fmt.Sprintf("{owner %q, repo %q, head %q, base %q}", a.Owner, a.Repo, a.Head, a.Base)
}
