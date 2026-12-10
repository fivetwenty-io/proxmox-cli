package lab

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/fivetwenty-io/proxmox-cli/internal/config"
)

// labVerbClass says what a lab verb may change. It decides one thing: whether
// the verb may act on a lab whose only configuration problem is a vnet ID it
// shares with another lab (config.LabSet.Colliding). Every other lab problem
// refuses every verb, whatever its class.
type labVerbClass string

const (
	// labVerbReadOnly reads state and changes nothing, from the outer
	// Proxmox VE API or pmx's own config. A read that reaches the lab's
	// guests, such as `nfs status`, `cluster status`, and `ceph status`, is
	// labVerbNetwork instead.
	labVerbReadOnly labVerbClass = "read-only"

	// labVerbLabResources changes only the lab's own VMs and per-lab
	// resources, reached through the outer Proxmox VE API, the outer node
	// that hosts the lab's dataset, or pmx's own config and keychain: power
	// state, VM deletion, the resource pool, the storage definition, the ZFS
	// dataset and its quota, access grants, and the lab's pmx context. It
	// never creates, changes, or deletes an SDN zone, vnet, or subnet, an NFS
	// export, or an export ACL, and it never reaches the lab's guests over
	// their mgmt addresses.
	labVerbLabResources labVerbClass = "lab-resources"

	// labVerbNetwork covers every verb that creates, changes, or deletes
	// network state (the outer SDN zone, vnets, and subnets, NFS exports and
	// their ACLs, the nested cluster's SDN, the nested nodes' bonds and
	// bridges, or a guest's addresses), and every verb that changes anything
	// inside the lab's guests, over ssh to their mgmt addresses or through
	// the nested cluster's API. A read that reaches the guests the same way
	// is in this class too (`nfs status`, `cluster status`, `ceph status`),
	// because it could report another lab's data, and `ceph status` would
	// send this lab's context token to another lab's node. Those addresses
	// sit behind the lab's vnet, so while another lab shares the vnet ID,
	// pmx cannot be sure they reach this lab's guests. A verb missing from
	// labVerbClasses is in this class.
	labVerbNetwork labVerbClass = "network"
)

// labVerbClasses classifies every `pmx lab` verb, keyed by its command path
// below `lab` ("status", "net apply"). This table is the one place a verb
// declares its class. Group applies it to the command tree, and a test fails
// when a runnable verb is missing from it or an entry names no verb. A verb
// that is not listed is treated as labVerbNetwork, so a forgotten entry
// refuses rather than acts.
var labVerbClasses = map[string]labVerbClass{
	"list":             labVerbReadOnly,
	"status":           labVerbReadOnly,
	"config show":      labVerbReadOnly,
	"start":            labVerbLabResources,
	"stop":             labVerbLabResources,
	"destroy":          labVerbLabResources,
	"access grant":     labVerbLabResources,
	"quota set":        labVerbLabResources,
	"config init":      labVerbLabResources,
	"config add":       labVerbLabResources,
	"context rm":       labVerbLabResources,
	"cluster status":   labVerbNetwork,
	"nfs status":       labVerbNetwork,
	"ceph status":      labVerbNetwork,
	"create":           labVerbNetwork,
	"scale":            labVerbNetwork,
	"net apply":        labVerbNetwork,
	"nfs attach":       labVerbNetwork,
	"nfs detach":       labVerbNetwork,
	"sdn apply":        labVerbNetwork,
	"sdn vlan apply":   labVerbNetwork,
	"hostnet apply":    labVerbNetwork,
	"cluster init":     labVerbNetwork,
	"cluster join":     labVerbNetwork,
	"cluster expected": labVerbNetwork,
	"qdevice add":      labVerbNetwork,
	"qdevice remove":   labVerbNetwork,
	"context sync":     labVerbNetwork,
	"ceph install":     labVerbNetwork,
	"ceph init":        labVerbNetwork,
	"ceph mon":         labVerbNetwork,
	"ceph mgr":         labVerbNetwork,
	"ceph osd":         labVerbNetwork,
	"ceph pool":        labVerbNetwork,
}

// labVerbClassAnnotation is the cobra annotation key that carries a verb's
// labVerbClass, set by declareLabVerbs.
const labVerbClassAnnotation = "pmx.lab.verb-class"

// toleratesSharedVnetID reports whether a verb of class c may act on a lab
// whose only configuration problem is a vnet ID it shares with another lab.
func (c labVerbClass) toleratesSharedVnetID() bool {
	return c == labVerbReadOnly || c == labVerbLabResources
}

// labVerbClassOf returns the class declareLabVerbs recorded on cmd. A command
// with no class, or one this build does not know, is labVerbNetwork.
func labVerbClassOf(cmd *cobra.Command) labVerbClass {
	if cmd == nil {
		return labVerbNetwork
	}
	switch c := labVerbClass(cmd.Annotations[labVerbClassAnnotation]); c {
	case labVerbReadOnly, labVerbLabResources:
		return c
	default:
		return labVerbNetwork
	}
}

// declareLabVerbs applies labVerbClasses to every runnable command below
// group: it records the verb's class in its annotations and wraps its RunE
// so stderr notes collected through labVerbNotes print after the command's
// own output, whether or not it fails. A runnable command missing from the
// table gets the wrapper but no class, so it counts as labVerbNetwork.
func declareLabVerbs(group *cobra.Command) {
	for _, sub := range group.Commands() {
		declareLabVerb(sub, sub.Name())
	}
}

// declareLabVerb applies declareLabVerbs to cmd, whose path below `lab` is
// path, and to every command below it.
func declareLabVerb(cmd *cobra.Command, path string) {
	if cmd.RunE != nil {
		if class, ok := labVerbClasses[path]; ok {
			if cmd.Annotations == nil {
				cmd.Annotations = make(map[string]string)
			}
			cmd.Annotations[labVerbClassAnnotation] = string(class)
		}
		cmd.RunE = withLabVerbNotes(cmd.RunE)
	}
	for _, sub := range cmd.Commands() {
		declareLabVerb(sub, path+" "+sub.Name())
	}
}

// labVerbNotesKey is the context key under which withLabVerbNotes stores the
// buffer labVerbNotes returns.
type labVerbNotesKey struct{}

// withLabVerbNotes wraps run so that notes written through labVerbNotes
// during the run are copied to the command's stderr once it returns.
func withLabVerbNotes(run func(*cobra.Command, []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		var notes bytes.Buffer
		parent := cmd.Context()
		if parent == nil {
			parent = context.Background()
		}
		cmd.SetContext(context.WithValue(parent, labVerbNotesKey{}, &notes))
		defer func() { _, _ = io.Copy(cmd.ErrOrStderr(), &notes) }()
		return run(cmd, args)
	}
}

// labVerbNotes returns the writer for stderr notes that should follow the
// command's own output. Outside a command declareLabVerbs wrapped, it is the
// command's stderr itself.
func labVerbNotes(cmd *cobra.Command) io.Writer {
	if ctx := cmd.Context(); ctx != nil {
		if buf, ok := ctx.Value(labVerbNotesKey{}).(*bytes.Buffer); ok {
			return buf
		}
	}
	return cmd.ErrOrStderr()
}

// flushLabVerbNotes writes the notes collected so far through labVerbNotes to
// the command's stderr now, and clears them so the deferred copy does not
// print them again. A verb that prompts calls it first, so the operator
// reads the notes before answering.
func flushLabVerbNotes(cmd *cobra.Command) {
	if ctx := cmd.Context(); ctx != nil {
		if buf, ok := ctx.Value(labVerbNotesKey{}).(*bytes.Buffer); ok {
			_, _ = io.Copy(cmd.ErrOrStderr(), buf)
			buf.Reset()
		}
	}
}

// writeSharedVnetIDWarning writes one stderr warning for collision c: the
// labs that share the vnet ID, the ID, what pmx refuses until it is fixed,
// and the fix.
func writeSharedVnetIDWarning(w io.Writer, c config.VnetIDCollision) {
	labs := c.Labs()
	quoted := make([]string, len(labs))
	for i, name := range labs {
		quoted[i] = fmt.Sprintf("%q", name)
	}

	key := "network.vnet_id"
	for _, use := range c.Uses {
		if use.Position != "network.vnet_id" {
			key = "network.vnet_id or network.vnets[].id"
			break
		}
	}

	// A use that names an ID other than the one pmx derives from the lab's
	// name, or that sits in network.vnets[], is already set by hand, so the
	// fix is to change it. When every use is the derived ID, the fix is to
	// give a lab an explicit one.
	fix := "set an explicit"
	if slices.ContainsFunc(c.Uses, usesSetByHand) {
		fix = "change"
	}

	// Count uses, not labs: a lab that names the ID twice counts twice.
	which := "one of them"
	if len(c.Uses) > 2 {
		which = "all but one of them"
	}

	_, _ = fmt.Fprintf(w,
		"warning: labs %s share vnet ID %q, so pmx refuses every lab verb that creates or changes their "+
			"network until each has its own vnet ID; %s %s on %s\n",
		joinOxford(quoted), c.ID, fix, key, which)
}

// usesSetByHand reports whether use names its vnet ID in the lab's own
// configuration, rather than taking the ID pmx derives from the lab's name.
func usesSetByHand(use config.VnetIDUse) bool {
	return use.Position != "network.vnet_id" || use.ID != config.DeriveVnetID(use.Lab)
}

// writeSharedVnetIDWarnings writes writeSharedVnetIDWarning for each
// collision, once per vnet ID.
func writeSharedVnetIDWarnings(w io.Writer, collisions []config.VnetIDCollision) {
	seen := make(map[string]bool, len(collisions))
	for _, c := range collisions {
		if seen[c.ID] {
			continue
		}
		seen[c.ID] = true
		writeSharedVnetIDWarning(w, c)
	}
}

// collidingLabCollisions returns every collision that involves a lab in
// set.Colliding, sorted by vnet ID and each listed once.
func collidingLabCollisions(set *config.LabSet) []config.VnetIDCollision {
	var out []config.VnetIDCollision
	for _, c := range set.VnetIDCollisions {
		if slices.ContainsFunc(c.Labs(), func(name string) bool {
			_, ok := set.Colliding[name]
			return ok
		}) {
			out = append(out, c)
		}
	}
	return out
}

// joinOxford joins items as English prose: "a", "a and b", "a, b, and c".
func joinOxford(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	case 2:
		return items[0] + " and " + items[1]
	default:
		return strings.Join(items[:len(items)-1], ", ") + ", and " + items[len(items)-1]
	}
}
