// Package rows keeps the project registry as one file per project in a private
// repository and publishes all of them to the builder's write-only secret.
package rows

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/MobAI-App/ios-builder/internal/github"
	"github.com/MobAI-App/ios-builder/internal/registry"
)

const dir = "projects"

// API is what rows needs from GitHub.
type API interface {
	GetRepository(ctx context.Context, owner, repo string) (*github.Repository, error)
	HeadSHA(ctx context.Context, owner, repo, branch string) (string, error)
	ListDirectory(ctx context.Context, owner, repo, dir, ref string) ([]github.File, error)
	GetFile(ctx context.Context, owner, repo, path, ref string) (*github.File, error)
	PutFile(ctx context.Context, owner, repo, branch, path, sha, message string, content []byte) (string, error)
	GetPublicKey(ctx context.Context, owner, repo string) (*github.PublicKey, error)
	CreateOrUpdateSecret(ctx context.Context, owner, repo, name, encryptedValue, keyID string) error
}

// Store is the private registry repository and the builder it feeds.
type Store struct {
	API                       API
	Owner, Repo               string // private registry repository
	BuilderOwner, BuilderRepo string
	// Wait is the pause before reading again when GitHub still serves the branch
	// as it was before this store's own write.
	Wait   time.Duration
	branch string
	// written maps the files this store wrote to their blob SHA.
	written map[string]string
}

// open refuses a public repository: rows name private projects.
func (s *Store) open(ctx context.Context) error {
	if s.branch != "" {
		return nil
	}
	repository, err := s.API.GetRepository(ctx, s.Owner, s.Repo)
	if err != nil {
		return fmt.Errorf("read registry repository %s/%s: %w; create it once with `gh repo create %s/%s --private --add-readme`", s.Owner, s.Repo, err, s.Owner, s.Repo)
	}
	if !repository.Private {
		return fmt.Errorf("registry repository %s/%s must be private", s.Owner, s.Repo)
	}
	s.branch = repository.DefaultRef
	return nil
}

func path(id string) (string, error) {
	if !registry.ProjectIDPattern.MatchString(id) {
		return "", errors.New("invalid project ID")
	}
	return dir + "/" + id + ".json", nil
}

func decode(file *github.File) (registry.Project, error) {
	var project registry.Project
	data, err := file.Decode()
	if err != nil {
		return project, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&project); err != nil {
		return project, err
	}
	err = project.Validate()
	return project, err
}

// Get returns one row and its blob SHA; found is false when there is none.
func (s *Store) Get(ctx context.Context, id string) (project registry.Project, sha string, found bool, err error) {
	name, err := path(id)
	if err != nil {
		return project, "", false, err
	}
	if err := s.open(ctx); err != nil {
		return project, "", false, err
	}
	file, err := s.API.GetFile(ctx, s.Owner, s.Repo, name, s.branch)
	if err != nil || file == nil {
		return project, "", false, err
	}
	project, err = decode(file)
	if err != nil {
		return project, "", false, fmt.Errorf("%s: %w", name, err)
	}
	return project, file.SHA, true, nil
}

// Put writes one row. sha is the value Get returned, empty for a new row.
func (s *Store) Put(ctx context.Context, id, sha string, project *registry.Project) error {
	name, err := path(id)
	if err != nil {
		return err
	}
	if err := project.Validate(); err != nil {
		return err
	}
	if err := s.open(ctx); err != nil {
		return err
	}
	data, err := json.MarshalIndent(project, "", "  ")
	if err != nil {
		return err
	}
	blob, err := s.API.PutFile(ctx, s.Owner, s.Repo, s.branch, name, sha, "Register "+project.Repo, append(data, '\n'))
	if err != nil {
		return err
	}
	if s.written == nil {
		s.written = map[string]string{}
	}
	s.written[name] = blob
	return nil
}

// current reports whether the listing at ref already has this store's writes.
func (s *Store) current(ctx context.Context, ref string) (bool, error) {
	if len(s.written) == 0 {
		return true, nil
	}
	files, err := s.API.ListDirectory(ctx, s.Owner, s.Repo, dir, ref)
	if err != nil {
		return false, err
	}
	found := 0
	for i := range files {
		if s.written[files[i].Path] == files[i].SHA {
			found++
		}
	}
	return found == len(s.written), nil
}

func (s *Store) read(ctx context.Context, ref string) (map[string]registry.Project, error) {
	files, err := s.API.ListDirectory(ctx, s.Owner, s.Repo, dir, ref)
	if err != nil {
		return nil, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	projects := make(map[string]registry.Project, len(files))
	for i := range files {
		id, ok := strings.CutSuffix(files[i].Name, ".json")
		if !ok || files[i].Type != "file" {
			continue
		}
		if !registry.ProjectIDPattern.MatchString(id) {
			return nil, fmt.Errorf("%s is not named after a project ID", files[i].Path)
		}
		file, err := s.API.GetFile(ctx, s.Owner, s.Repo, files[i].Path, ref)
		if err != nil || file == nil {
			return nil, fmt.Errorf("read %s: %v", files[i].Path, err)
		}
		project, err := decode(file)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", files[i].Path, err)
		}
		projects[id] = project
	}
	return projects, nil
}

// List returns every row.
func (s *Store) List(ctx context.Context) (map[string]registry.Project, error) {
	if err := s.open(ctx); err != nil {
		return nil, err
	}
	head, err := s.API.HeadSHA(ctx, s.Owner, s.Repo, s.branch)
	if err != nil {
		return nil, err
	}
	return s.read(ctx, head)
}

// Publish writes all rows to the builder secret and returns how many. It
// repeats when the repository moved meanwhile, so a slower concurrent publish
// cannot leave an older list in place.
func (s *Store) Publish(ctx context.Context) (int, error) {
	if err := s.open(ctx); err != nil {
		return 0, err
	}
	for range 10 {
		head, err := s.API.HeadSHA(ctx, s.Owner, s.Repo, s.branch)
		if err != nil {
			return 0, err
		}
		upToDate, err := s.current(ctx, head)
		if err != nil {
			return 0, err
		}
		if !upToDate {
			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-time.After(s.Wait):
			}
			continue
		}
		projects, err := s.read(ctx, head)
		if err != nil {
			return 0, err
		}
		value := registry.Registry{Version: registry.SchemaVersion, Revision: uint64(time.Now().Unix()), Projects: projects} //nolint:gosec // the clock is after 1970
		plaintext, err := value.Marshal()
		if err != nil {
			return 0, err
		}
		key, err := s.API.GetPublicKey(ctx, s.BuilderOwner, s.BuilderRepo)
		if err != nil {
			return 0, fmt.Errorf("read builder secret encryption key: %w", err)
		}
		ciphertext, err := github.EncryptSecret(key.Key, string(plaintext))
		if err != nil {
			return 0, err
		}
		if err := s.API.CreateOrUpdateSecret(ctx, s.BuilderOwner, s.BuilderRepo, registry.RowsSecretName, ciphertext, key.KeyID); err != nil {
			return 0, fmt.Errorf("update protected project registry: %w", err)
		}
		after, err := s.API.HeadSHA(ctx, s.Owner, s.Repo, s.branch)
		if err != nil {
			return 0, err
		}
		if after == head {
			return len(projects), nil
		}
	}
	return 0, errors.New("the registry repository keeps changing; run `builder central sync` again")
}
