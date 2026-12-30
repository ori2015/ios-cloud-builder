package rows

import (
	"context"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/MobAI-App/ios-builder/internal/github"
	"github.com/MobAI-App/ios-builder/internal/registry"
)

type fake struct {
	private  bool
	files    map[string][]byte
	head     int
	secrets  []string
	onSecret func()
	stale    int // reads of the head that still show the branch before the writes
}

func (f *fake) GetRepository(context.Context, string, string) (*github.Repository, error) {
	return &github.Repository{Private: f.private, DefaultRef: "main"}, nil
}
func (f *fake) HeadSHA(context.Context, string, string, string) (string, error) {
	if f.stale > 0 {
		f.stale--
		return "old", nil
	}
	return strconv.Itoa(f.head), nil
}
func (f *fake) ListDirectory(_ context.Context, _, _, _, ref string) ([]github.File, error) {
	if ref == "old" {
		return nil, nil
	}
	var files []github.File
	for path := range f.files {
		files = append(files, github.File{Name: strings.TrimPrefix(path, "projects/"), Path: path, Type: "file", SHA: string(f.files[path])})
	}
	return files, nil
}
func (f *fake) GetFile(_ context.Context, _, _, path, _ string) (*github.File, error) {
	data, ok := f.files[path]
	if !ok {
		return nil, nil
	}
	return &github.File{SHA: string(data), Content: base64.StdEncoding.EncodeToString(data)}, nil
}
func (f *fake) PutFile(_ context.Context, _, _, _, path, sha, _ string, content []byte) (string, error) {
	if string(f.files[path]) != sha {
		return "", errors.New("409 conflict")
	}
	f.files[path] = content
	f.head++
	return string(content), nil
}
func (f *fake) GetPublicKey(context.Context, string, string) (*github.PublicKey, error) {
	return &github.PublicKey{KeyID: "1", Key: base64.StdEncoding.EncodeToString(make([]byte, 32))}, nil
}
func (f *fake) CreateOrUpdateSecret(_ context.Context, _, _, name, _, _ string) error {
	f.secrets = append(f.secrets, name)
	if f.onSecret != nil {
		f.onSecret()
		f.onSecret = nil
	}
	return nil
}

func project(repo string) *registry.Project {
	return &registry.Project{Owner: "o", Repo: repo, Configuration: "Debug", FrameworkHint: "native", SnapshotNamespace: strings.Repeat("a", 32)}
}

var idA, idB = "p_" + strings.Repeat("a", 32), "p_" + strings.Repeat("b", 32)

func TestRowsDoNotOverwriteEachOther(t *testing.T) {
	ctx := context.Background()
	f := &fake{private: true, files: map[string][]byte{}}
	s := &Store{API: f}
	if err := s.Put(ctx, idA, "", project("a")); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(ctx, idB, "", project("b")); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(ctx, idA, "", project("stale")); err == nil {
		t.Fatal("a stale write replaced a row")
	}
	all, err := s.List(ctx)
	if err != nil || len(all) != 2 || all[idA].Repo != "a" {
		t.Fatalf("rows = %v, %v", all, err)
	}
}

func TestPublishRepeatsWhenTheRepositoryMoved(t *testing.T) {
	ctx := context.Background()
	f := &fake{private: true, files: map[string][]byte{}}
	s := &Store{API: f}
	if err := s.Put(ctx, idA, "", project("a")); err != nil {
		t.Fatal(err)
	}
	f.onSecret = func() { _ = s.Put(ctx, idB, "", project("b")) }
	count, err := s.Publish(ctx)
	if err != nil || count != 2 || len(f.secrets) != 2 || f.secrets[0] != registry.RowsSecretName {
		t.Fatalf("count=%d secrets=%v err=%v", count, f.secrets, err)
	}
}

func TestPublicRegistryRepositoryIsRefused(t *testing.T) {
	s := &Store{API: &fake{files: map[string][]byte{}}}
	if err := s.Put(context.Background(), idA, "", project("a")); err == nil {
		t.Fatal("wrote a private project to a public repository")
	}
}

func TestPublishWaitsForItsOwnWrite(t *testing.T) {
	ctx := context.Background()
	f := &fake{private: true, files: map[string][]byte{}}
	s := &Store{API: f}
	if err := s.Put(ctx, idA, "", project("a")); err != nil {
		t.Fatal(err)
	}
	f.stale = 2
	if count, err := s.Publish(ctx); err != nil || count != 1 || len(f.secrets) != 1 {
		t.Fatalf("count=%d secrets=%v err=%v", count, f.secrets, err)
	}
}
