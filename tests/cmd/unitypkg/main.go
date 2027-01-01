// Command unitypkg guards the Unity package without needing Unity. Packages
// installed from a git URL or a tarball are read-only, so Unity cannot create
// missing .meta files there and silently skips the asset instead.
//
//	unitypkg check [-tarball file.tgz] <package dir>
//	unitypkg fix <package dir>
//	unitypkg release <version> <package dir>
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/nipalab/nipa/internal/unitymeta"
)

const usage = "usage: unitypkg check [-tarball file.tgz] <dir> | fix <dir> | release <version> <dir>"

var (
	guidLine         = regexp.MustCompile(`(?m)^guid: ([0-9a-f]{32})\r?$`)
	changelogHeading = regexp.MustCompile(`(?m)^## \[?([^\]\s]+)`)
)

// importers maps the extensions whose .meta can be written by hand. Other
// types carry importer settings only Unity knows.
var importers = map[string]string{
	".asmdef": "AssemblyDefinitionImporter",
	".cs":     "MonoImporter",
	".json":   "TextScriptImporter",
	".md":     "TextScriptImporter",
	".txt":    "TextScriptImporter",
}

// tree holds the files Unity imports, by slash separated path. Folders are
// implied by their files: git and npm do not carry empty ones.
type tree map[string][]byte

func loadDir(dir string) (tree, error) {
	t := tree{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == dir {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if unitymeta.Ignored(rel) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		t[rel], err = os.ReadFile(p)
		return err
	})
	if err != nil {
		return nil, err
	}
	if _, ok := t["package.json"]; !ok {
		return nil, fmt.Errorf("%s has no package.json", dir)
	}
	return t, nil
}

// loadTarball reads an npm tarball, whose files all sit below package/.
func loadTarball(file string) (tree, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	t := tree{}
	for r := tar.NewReader(gz); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return t, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		rel, ok := strings.CutPrefix(h.Name, "package/")
		if h.Typeflag != tar.TypeReg || !ok || unitymeta.Ignored(rel) {
			continue
		}
		if t[rel], err = io.ReadAll(r); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
	}
}

// assets returns everything that needs a .meta, mapped to whether it is a folder.
func (t tree) assets() map[string]bool {
	out := map[string]bool{}
	for p := range t {
		if !strings.HasSuffix(p, ".meta") {
			out[p] = false
		}
		for d := path.Dir(p); d != "."; d = path.Dir(d) {
			out[d] = true
		}
	}
	return out
}

func (t tree) missing() []string {
	var out []string
	for p := range t.assets() {
		if _, ok := t[p+".meta"]; !ok {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func (t tree) orphans() []string {
	assets := t.assets()
	var out []string
	for p := range t {
		if asset, ok := strings.CutSuffix(p, ".meta"); ok {
			if _, exists := assets[asset]; !exists {
				out = append(out, p)
			}
		}
	}
	sort.Strings(out)
	return out
}

// problems lists every .meta mistake in the tree.
func (t tree) problems() []string {
	var out []string
	for _, p := range t.missing() {
		out = append(out, p+": no .meta file")
	}
	for _, p := range t.orphans() {
		out = append(out, p+": its asset does not exist")
	}
	metas := make([]string, 0, len(t))
	for p := range t {
		if strings.HasSuffix(p, ".meta") {
			metas = append(metas, p)
		}
	}
	sort.Strings(metas)
	owner := map[string]string{}
	for _, p := range metas {
		m := guidLine.FindSubmatch(t[p])
		if m == nil {
			out = append(out, p+": no valid guid (32 lowercase hex digits)")
			continue
		}
		guid := string(m[1])
		if first, dup := owner[guid]; dup {
			out = append(out, fmt.Sprintf("%s: guid %s is already used by %s", p, guid, first))
			continue
		}
		owner[guid] = p
	}
	return out
}

// tarballProblems checks the packed tree and that it carries every source file.
func tarballProblems(src, packed tree) []string {
	var out []string
	for p, data := range src {
		got, ok := packed[p]
		switch {
		case !ok:
			out = append(out, p+": not in the tarball")
		case !bytes.Equal(got, data):
			out = append(out, p+": differs from the tarball")
		}
	}
	sort.Strings(out)
	for _, p := range packed.problems() {
		out = append(out, "tarball: "+p)
	}
	return out
}

func fail(problems []string) error {
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("%d problem(s):\n  %s", len(problems), strings.Join(problems, "\n  "))
}

func check(dir, tarball string) (string, error) {
	src, err := loadDir(dir)
	if err != nil {
		return "", err
	}
	problems := src.problems()
	if tarball != "" {
		packed, err := loadTarball(tarball)
		if err != nil {
			return "", err
		}
		problems = append(problems, tarballProblems(src, packed)...)
	}
	return fmt.Sprintf("ok: %d assets have a valid .meta", len(src.assets())), fail(problems)
}

func newGUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails, see crypto/rand
	return hex.EncodeToString(b[:])
}

func metaFor(asset string, folder bool, guid string) (string, error) {
	importer, extra := importers[strings.ToLower(path.Ext(asset))], ""
	switch {
	case folder:
		importer = "DefaultImporter"
	case asset == "package.json":
		importer = "PackageManifestImporter"
	case importer == "":
		return "", fmt.Errorf("%s: open the package in Unity to create this .meta, its importer is not known here", asset)
	case importer == "MonoImporter":
		extra = "  serializedVersion: 2\n  defaultReferences: []\n  executionOrder: 0\n  icon: {instanceID: 0}\n"
	}
	head := "fileFormatVersion: 2\nguid: " + guid + "\n"
	if folder {
		head += "folderAsset: yes\n"
	}
	return head + importer + ":\n  externalObjects: {}\n" + extra +
		"  userData: \n  assetBundleName: \n  assetBundleVariant: \n", nil
}

// fix writes only the missing .meta files. A GUID is permanent, so existing
// files are never touched, and an orphan stops it: that is usually a moved
// asset whose .meta (and GUID) has to move along.
func fix(dir string) (string, error) {
	src, err := loadDir(dir)
	if err != nil {
		return "", err
	}
	if orphans := src.orphans(); len(orphans) > 0 {
		return "", fmt.Errorf("move or delete these .meta files with their asset first:\n  %s", strings.Join(orphans, "\n  "))
	}
	assets, missing := src.assets(), src.missing()
	contents := make([]string, len(missing))
	for i, p := range missing {
		if contents[i], err = metaFor(p, assets[p], newGUID()); err != nil {
			return "", err
		}
	}
	for i, p := range missing {
		if err := writeNew(filepath.Join(dir, filepath.FromSlash(p))+".meta", contents[i]); err != nil {
			return "", err
		}
	}
	if _, err := check(dir, ""); err != nil {
		return "", err
	}
	return fmt.Sprintf("created %d .meta file(s)", len(missing)), nil
}

func writeNew(file, content string) error {
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(content)
	return errors.Join(err, f.Close())
}

// release checks that package.json and the newest changelog section name the
// version. A prerelease (X.Y.Z-suffix) may leave the changelog at Unreleased.
func release(version, dir string) (string, error) {
	want := strings.TrimPrefix(version, "v")
	src, err := loadDir(dir)
	if err != nil {
		return "", err
	}
	var manifest struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(src["package.json"], &manifest); err != nil {
		return "", fmt.Errorf("package.json: %w", err)
	}
	heading := ""
	if m := changelogHeading.FindSubmatch(src["CHANGELOG.md"]); m != nil {
		heading = string(m[1])
	}
	unreleased := strings.Contains(want, "-") && heading == "Unreleased"
	if manifest.Version != want || (heading != want && !unreleased) {
		return "", fmt.Errorf("package.json (%s) and the first section of CHANGELOG.md (%s) must both name %s", manifest.Version, heading, want)
	}
	return "ok: package.json and CHANGELOG.md are ready for " + want, nil
}

func run(args []string) (string, error) {
	if len(args) == 0 {
		return "", errors.New(usage)
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	tarball := ""
	if args[0] == "check" {
		flags.StringVar(&tarball, "tarball", "", "packed package to verify against the folder")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return "", fmt.Errorf("%w\n%s", err, usage)
	}
	switch {
	case args[0] == "check" && flags.NArg() == 1:
		return check(flags.Arg(0), tarball)
	case args[0] == "fix" && flags.NArg() == 1:
		return fix(flags.Arg(0))
	case args[0] == "release" && flags.NArg() == 2:
		return release(flags.Arg(0), flags.Arg(1))
	}
	return "", errors.New(usage)
}

func main() {
	log.SetFlags(0)
	msg, err := run(os.Args[1:])
	if err != nil {
		log.Fatalf("unitypkg: %v", err)
	}
	fmt.Println(msg)
}
