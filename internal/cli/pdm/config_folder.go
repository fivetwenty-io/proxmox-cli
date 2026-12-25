package pdm

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"

	"github.com/spf13/cobra"

	pdmconfig "github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/pdm/config"

	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

// newConfigFolderCmd builds `pmx pdm config folder`, which manages the remote
// folders of the Datacenter Manager (/config/folders). A folder path is the
// names of its parents and its own, joined by "/".
func newConfigFolderCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "folder",
		Short: "Manage remote folders",
		Long: "List, create, update, and delete the folders that remotes are organized in, and " +
			"read or replace their notes. A folder is named by its path, which is the names of its " +
			"parent folders and its own, joined by '/'. The same path, below /folder, is its access " +
			"control path.",
	}
	cmd.AddCommand(
		newConfigFolderLsCmd(), newConfigFolderAddCmd(), newConfigFolderUpdateCmd(),
		newConfigFolderDeleteCmd(), newConfigFolderNotesCmd(),
	)
	return cmd
}

func newConfigFolderLsCmd() *cobra.Command {
	var folder string
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List remote folders",
		Long: "List the remote folders that you can read, with the parents that lead to them. A " +
			"parent that you can only pass through is marked as ancestor-only. --folder reads one " +
			"folder instead.",
		Example: `  pmx pdm config folder ls
  pmx pdm config folder ls --folder production/europe`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			deps := cli.GetDeps(cmd)
			params := &pdmconfig.ListFoldersParams{}
			if cmd.Flags().Changed("folder") {
				params.Folder = new(folder)
			}

			resp, err := deps.PDM.Config.ListFolders(cmd.Context(), params)
			if err != nil {
				return fmt.Errorf("list folders: %w", err)
			}

			entries := decodeRawList(rawItemsOf(resp))
			slices.SortFunc(entries, func(a, b map[string]any) int {
				return cmp.Compare(scalarString(a["folder"]), scalarString(b["folder"]))
			})
			rows := make([][]string, 0, len(entries))
			for _, e := range entries {
				rows = append(rows, []string{
					scalarString(e["folder"]), scalarString(e["comment"]), scalarString(e["ancestor-only"]),
				})
			}

			res := output.Result{Headers: []string{"FOLDER", "COMMENT", "ANCESTOR-ONLY"}, Rows: rows, Raw: entries}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
	cmd.Flags().StringVar(&folder, "folder", "", "read only this folder path")
	return cmd
}

func newConfigFolderAddCmd() *cobra.Command {
	var comment, digest string
	cmd := &cobra.Command{
		Use:   "add <folder>",
		Short: "Create a remote folder",
		Long: "Create a remote folder, at the top level or in an existing folder. Give the whole " +
			"path of the new folder, with '/' between the names.",
		Example: `  pmx pdm config folder add production
  pmx pdm config folder add production/europe --comment "Frankfurt and Vienna"`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			folder := args[0]
			params := &pdmconfig.CreateFoldersParams{Folder: folder}
			if cmd.Flags().Changed("comment") {
				params.Comment = new(comment)
			}
			if cmd.Flags().Changed("digest") {
				params.Digest = new(digest)
			}

			if err := deps.PDM.Config.CreateFolders(cmd.Context(), params); err != nil {
				return fmt.Errorf("create folder %q: %w", folder, err)
			}

			res := output.Result{Message: fmt.Sprintf("Folder %q created.", folder)}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
	f := cmd.Flags()
	f.StringVar(&comment, "comment", "", "comment for the folder")
	f.StringVar(&digest, "digest", "", "only create if the current config digest matches")
	return cmd
}

func newConfigFolderUpdateCmd() *cobra.Command {
	var (
		comment, digest, aclDigest, remotesDigest string
		remotes, clearProps                       []string
	)
	cmd := &cobra.Command{
		Use:   "update <folder>",
		Short: "Update a folder's comment, or move remotes into it",
		Long: "Change the comment of a remote folder, or move remotes into it with --remote. The " +
			"remotes are moved together or not at all. Moving is refused if the access control list " +
			"changed since --acl-digest, or if the remote placements changed since --remotes-digest.",
		Example: `  pmx pdm config folder update production --comment "Live clusters"
  pmx pdm config folder update production --remote cluster-a --remote cluster-b
  pmx pdm config folder update production --delete comment`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			folder := args[0]
			fl := cmd.Flags()
			if !fl.Changed("comment") && !fl.Changed("delete") && !fl.Changed("remote") {
				return fmt.Errorf("no changes requested for folder %q: pass --comment, --delete, or --remote", folder)
			}

			params := &pdmconfig.UpdateFoldersParams{Folder: folder, Delete: clearProps, Remotes: remotes}
			if fl.Changed("comment") {
				params.Comment = new(comment)
			}
			if fl.Changed("digest") {
				params.Digest = new(digest)
			}
			if fl.Changed("acl-digest") {
				params.AclDigest = new(aclDigest)
			}
			if fl.Changed("remotes-digest") {
				params.RemotesDigest = new(remotesDigest)
			}

			if err := deps.PDM.Config.UpdateFolders(cmd.Context(), params); err != nil {
				return fmt.Errorf("update folder %q: %w", folder, err)
			}

			res := output.Result{Message: fmt.Sprintf("Folder %q updated.", folder)}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
	f := cmd.Flags()
	f.StringVar(&comment, "comment", "", "comment for the folder")
	f.StringArrayVar(&clearProps, "delete", nil, "property to clear, which can only be comment (repeatable)")
	f.StringArrayVar(&remotes, "remote", nil, "ID of a remote to move into the folder (repeatable)")
	f.StringVar(&digest, "digest", "", "only update if the current config digest matches")
	f.StringVar(&aclDigest, "acl-digest", "", "only move if the access control list still has this digest")
	f.StringVar(&remotesDigest, "remotes-digest", "", "only move if the remote placements still have this digest")
	return cmd
}

func newConfigFolderDeleteCmd() *cobra.Command {
	var (
		digest string
		yes    bool
	)
	cmd := &cobra.Command{
		Use:   "delete <folder>",
		Short: "Delete an empty remote folder",
		Long: "Remove an empty remote folder, together with its permission entries and its notes. " +
			"This is destructive: pass --yes/-y to confirm.",
		Example: `  pmx pdm config folder delete production/europe --yes`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			folder := args[0]
			if !yes {
				return fmt.Errorf("refusing to delete folder %q without confirmation: pass --yes/-y", folder)
			}

			params := &pdmconfig.DeleteFoldersParams{Folder: folder}
			if cmd.Flags().Changed("digest") {
				params.Digest = new(digest)
			}

			if err := deps.PDM.Config.DeleteFolders(cmd.Context(), params); err != nil {
				return fmt.Errorf("delete folder %q: %w", folder, err)
			}

			res := output.Result{Message: fmt.Sprintf("Folder %q deleted.", folder)}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
	f := cmd.Flags()
	f.StringVar(&digest, "digest", "", "only delete if the current config digest matches")
	f.BoolVarP(&yes, "yes", "y", false, "confirm the destructive operation without prompting")
	return cmd
}

func newConfigFolderNotesCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "notes",
		Short: "Inspect and update the notes of a folder",
		Long:  "Show and replace the free-text notes of a remote folder.",
	}
	cmd.AddCommand(newConfigFolderNotesShowCmd(), newConfigFolderNotesUpdateCmd())
	return cmd
}

// readFolderNotes returns the notes of a folder. An unset note is the empty string.
func readFolderNotes(cmd *cobra.Command, deps *cli.Deps, folder string) (string, error) {
	resp, err := deps.PDM.Config.ListFoldersNotes(cmd.Context(), &pdmconfig.ListFoldersNotesParams{Folder: folder})
	if err != nil {
		return "", fmt.Errorf("get notes of folder %q: %w", folder, err)
	}
	if resp == nil || len(*resp) == 0 {
		return "", nil
	}
	notes, err := decodeRawString(*resp)
	if err != nil {
		return "", fmt.Errorf("decode notes of folder %q: %w", folder, err)
	}
	return notes, nil
}

func newConfigFolderNotesShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "show <folder>",
		Short:   "Show the notes of a folder",
		Long:    "Show the free-text notes of a remote folder.",
		Example: `  pmx pdm config folder notes show production`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			notes, err := readFolderNotes(cmd, deps, args[0])
			if err != nil {
				return err
			}

			doc := map[string]string{"notes": notes}
			res := output.Result{Single: doc, Raw: doc, Message: notes}
			if notes == "" {
				res = output.Result{Raw: doc, Message: "No notes are set."}
			}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
}

func newConfigFolderNotesUpdateCmd() *cobra.Command {
	var notes, digest string
	cmd := &cobra.Command{
		Use:   "update <folder>",
		Short: "Replace the notes of a folder",
		Long: "Replace the free-text notes of a remote folder. --notes is required, and an empty " +
			"string clears the notes. The server only accepts the change if the notes still have the " +
			"digest that is sent with it. Without --digest the current notes are read first and their " +
			"SHA-256 digest is sent. Pass --digest to insist on notes that you read earlier.",
		Example: `  pmx pdm config folder notes update production --notes "Call the platform team first"`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			folder := args[0]
			sum := digest
			if !cmd.Flags().Changed("digest") {
				current, err := readFolderNotes(cmd, deps, folder)
				if err != nil {
					return err
				}
				hash := sha256.Sum256([]byte(current))
				sum = hex.EncodeToString(hash[:])
			}

			err := deps.PDM.Config.UpdateFoldersNotes(cmd.Context(),
				&pdmconfig.UpdateFoldersNotesParams{Folder: folder, Notes: notes, Digest: sum})
			if err != nil {
				return fmt.Errorf("update notes of folder %q: %w", folder, err)
			}

			res := output.Result{Message: fmt.Sprintf("Notes of folder %q updated.", folder)}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
	f := cmd.Flags()
	f.StringVar(&notes, "notes", "", "new notes text (required, and an empty string clears it)")
	f.StringVar(&digest, "digest", "", "SHA-256 digest that the current notes must have")
	cli.MustMarkRequired(cmd, "notes")
	return cmd
}
