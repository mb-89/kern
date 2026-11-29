package hooks

import (
	"kern/components/files"
	"kern/components/github"
	"kern/index"
)

// Environment is the options of the binary's door: the root is the core's
// working directory, which the start makes the checkout's root.
func Environment() Options { return Options{} }

// Component is the door a binary carries, asking the binary's files and
// GitHub components' rules and the git door's; importing this package
// registers it, and only a wiring's enabled instance runs it.
var Component = New(Environment(), files.Component, github.Component)

func init() { index.Register(Component.Component) }
