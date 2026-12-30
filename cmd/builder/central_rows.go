package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/MobAI-App/ios-builder/internal/auth"
	"github.com/MobAI-App/ios-builder/internal/github"
	"github.com/MobAI-App/ios-builder/internal/registry"
	"github.com/MobAI-App/ios-builder/internal/rows"
	"github.com/spf13/cobra"
)

var centralListCmd = &cobra.Command{
	Use:   "list",
	Short: "List the registered projects",
	Args:  cobra.NoArgs,
	RunE:  runCentralList,
}

var centralSetCmd = &cobra.Command{
	Use:   "set PROJECT_ID",
	Short: "Add or change one project's row and publish the registry",
	Args:  cobra.ExactArgs(1),
	RunE:  runCentralSet,
}

var centralSyncCmd = &cobra.Command{
	Use:   "sync",
	Short: "Publish the registry after editing rows on GitHub",
	Args:  cobra.NoArgs,
	RunE:  runCentralSync,
}

// rowFields maps `central set` flags to the row's fields.
var rowFields = map[string]func(*registry.Project) *string{
	"owner":              func(p *registry.Project) *string { return &p.Owner },
	"repo":               func(p *registry.Project) *string { return &p.Repo },
	"bundle-id":          func(p *registry.Project) *string { return &p.BundleID },
	"app-path":           func(p *registry.Project) *string { return &p.AppPath },
	"ios-path":           func(p *registry.Project) *string { return &p.IOSPath },
	"scheme":             func(p *registry.Project) *string { return &p.Scheme },
	"configuration":      func(p *registry.Project) *string { return &p.Configuration },
	"framework":          func(p *registry.Project) *string { return &p.FrameworkHint },
	"snapshot-namespace": func(p *registry.Project) *string { return &p.SnapshotNamespace },
	"macos-build-script": func(p *registry.Project) *string { return &p.MacOSBuildScript },
	"macos-artifact":     func(p *registry.Project) *string { return &p.MacOSArtifact },
}

func init() {
	centralCmd.AddCommand(centralListCmd, centralSetCmd, centralSyncCmd)
	for _, command := range []*cobra.Command{centralListCmd, centralSetCmd, centralSyncCmd} {
		command.Flags().String("builder", "", "Public builder as OWNER/REPO (default: from builder.json)")
		command.Flags().String("registry-repo", "", "Private repository holding one row per project (default: ios-builder-registry next to the builder)")
	}
	names := make([]string, 0, len(rowFields))
	for name := range rowFields {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		centralSetCmd.Flags().String(name, "", "Row field "+name)
	}
}

// rowStore resolves the registry repository: --registry-repo, else the default next to the builder.
func rowStore(cmd *cobra.Command, client *github.Client, builderOwner, builderRepo string) *rows.Store {
	store := &rows.Store{API: client, Owner: builderOwner, Repo: registry.RowsRepo, BuilderOwner: builderOwner, BuilderRepo: builderRepo, Wait: 2 * time.Second}
	if value, _ := cmd.Flags().GetString("registry-repo"); value != "" {
		if owner, repo, ok := strings.Cut(value, "/"); ok {
			store.Owner, store.Repo = owner, repo
		} else {
			store.Repo = value
		}
	}
	return store
}

func commandStore(cmd *cobra.Command) (*rows.Store, error) {
	name, _ := cmd.Flags().GetString("builder")
	if name == "" {
		cfg, err := loadConfig()
		if err != nil || !cfg.IsCentral() {
			return nil, errors.New("run inside a configured project or pass --builder OWNER/REPO")
		}
		name = cfg.Builder.Owner + "/" + cfg.Builder.Repo
	}
	owner, repo, ok := strings.Cut(name, "/")
	if !ok || owner == "" || repo == "" {
		return nil, errors.New("--builder must be OWNER/REPO")
	}
	token, _, err := auth.GetTokenWithSource()
	if err != nil {
		return nil, err
	}
	return rowStore(cmd, github.NewClient(token), owner, repo), nil
}

func runCentralList(cmd *cobra.Command, _ []string) error {
	store, err := commandStore(cmd)
	if err != nil {
		return err
	}
	projects, err := store.List(cmd.Context())
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(projects))
	for id := range projects {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int { return strings.Compare(projects[a].Repo, projects[b].Repo) })
	for _, id := range ids {
		p := projects[id]
		fmt.Printf("%s  %s/%s  %s\n", id, p.Owner, p.Repo, p.BundleID)
	}
	fmt.Printf("%d projects in %s/%s\n", len(ids), store.Owner, store.Repo)
	return nil
}

func runCentralSet(cmd *cobra.Command, args []string) error {
	store, err := commandStore(cmd)
	if err != nil {
		return err
	}
	project, sha, found, err := store.Get(cmd.Context(), args[0])
	if err != nil {
		return err
	}
	if !found {
		project = registry.Project{Configuration: "Debug", FrameworkHint: "auto", IOSPath: "."}
	}
	for name, field := range rowFields {
		if cmd.Flags().Changed(name) {
			*field(&project), _ = cmd.Flags().GetString(name)
		}
	}
	if project.SnapshotNamespace == "" {
		if project.SnapshotNamespace, err = registry.NewSnapshotNamespace(); err != nil {
			return err
		}
		fmt.Printf("Snapshot namespace (put it in builder.json): %s\n", project.SnapshotNamespace)
	}
	if err := store.Put(cmd.Context(), args[0], sha, &project); err != nil {
		return err
	}
	return publish(cmd, store)
}

func runCentralSync(cmd *cobra.Command, _ []string) error {
	store, err := commandStore(cmd)
	if err != nil {
		return err
	}
	return publish(cmd, store)
}

func publish(cmd *cobra.Command, store *rows.Store) error {
	count, err := store.Publish(cmd.Context())
	if err != nil {
		return err
	}
	fmt.Printf("Published %d projects to %s/%s.\n", count, store.BuilderOwner, store.BuilderRepo)
	return nil
}
