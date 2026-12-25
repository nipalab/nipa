package domain

import (
	"fmt"
	"path"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// MetadataDirName is the client's per-clone metadata directory. No tracked
// path may contain it as a segment, or a sync would overwrite clone metadata.
const MetadataDirName = ".nipa"

// ValidateRepoPath checks a pushed file path: relative and slash separated,
// every segment a valid name (see ValidatePathSegment), none of them the
// metadata directory. A leading slash is refused, not trimmed: the tree
// builder keys directories by the path as written, so "/a/f" used to lose
// the file and, next to "a/g", build the directory a twice.
func ValidateRepoPath(p string) error {
	return validateRepoPath(p, true)
}

// ValidateRemovedRepoPath checks a path a push removes. It allows a metadata
// directory segment so a push can still delete such a path stored before
// ValidateRepoPath rejected it; removing never writes it to a working copy.
func ValidateRemovedRepoPath(p string) error {
	return validateRepoPath(p, false)
}

func validateRepoPath(p string, rejectMetadata bool) error {
	if p == "" {
		return NewErrorUser("file path must not be empty")
	}
	for _, seg := range strings.Split(p, "/") {
		if checkSegment(seg) != "" {
			return NewErrorUser(fmt.Sprintf("invalid file path %q", p))
		}
		if rejectMetadata && IsMetadataSegment(seg) {
			return NewErrorUser(fmt.Sprintf("invalid file path %q: %s is reserved for clone metadata", p, MetadataDirName))
		}
	}
	return nil
}

// ValidatePathSegment checks one file or directory name taken from a tree: it
// must be a single, non-special path segment and not the metadata directory.
// These rules are unsafe to break on every operating system; the Windows-only
// ones are in ValidatePortablePathSegment.
func ValidatePathSegment(name string) error {
	if reason := checkSegment(name); reason != "" {
		return NewErrorUser(fmt.Sprintf("invalid name %q: %s", name, reason))
	}
	if IsMetadataSegment(name) {
		return NewErrorUser(fmt.Sprintf("invalid name %q: %s is reserved for clone metadata", name, MetadataDirName))
	}
	return nil
}

// ValidatePortablePathSegment is ValidatePathSegment plus the names Windows
// cannot store as written (UnportableReason).
func ValidatePortablePathSegment(name string) error {
	if err := ValidatePathSegment(name); err != nil {
		return err
	}
	if reason := UnportableReason(name); reason != "" {
		return NewErrorUser(fmt.Sprintf("invalid name %q: %s", name, reason))
	}
	return nil
}

// UnportableReason tells why Windows cannot store a valid name as written, ""
// when it can: a character it refuses (':' starts an NTFS alternate data
// stream), a trailing dot or space (silently stripped), or a reserved device
// name such as CON or LPT1, with or without an extension.
func UnportableReason(name string) string {
	for _, r := range name {
		switch {
		case r < ' ':
			return "contains a control character"
		case strings.ContainsRune(`:*?"<>|`, r):
			return fmt.Sprintf("contains '%c'", r)
		}
	}
	switch {
	case strings.HasSuffix(name, ".") || strings.HasSuffix(name, " "):
		return "ends with a dot or space"
	case isWindowsDeviceName(name):
		return "is a reserved Windows device name"
	}
	return ""
}

// UnportableNameMessage starts every refusal of a new name Windows cannot
// store, on the server and in the client.
const UnportableNameMessage = "names must be valid on Windows too, or a checkout there has to leave them out"

// DescribeUnportableName quotes a path whose last name Windows cannot store
// and says why.
func DescribeUnportableName(p string) string {
	return strconv.Quote(p) + " " + UnportableReason(path.Base(p))
}

// UnportablePrefix returns the part of p up to its first name Windows cannot
// store, "" when it can store them all.
func UnportablePrefix(p string) string {
	end := 0
	for _, seg := range strings.Split(p, "/") {
		end += len(seg)
		if UnportableReason(seg) != "" {
			return p[:end]
		}
		end++
	}
	return ""
}

// ValidateLocalPathSegment checks a name that is about to become a file or
// directory on this machine, adding the Windows rules when running there.
func ValidateLocalPathSegment(name string) error {
	return validateSegmentFor(runtime.GOOS, name)
}

func validateSegmentFor(goos, name string) error {
	if goos == "windows" {
		return ValidatePortablePathSegment(name)
	}
	return ValidatePathSegment(name)
}

// ValidateLocalPath checks every segment of a slash separated repository path
// with ValidateLocalPathSegment.
func ValidateLocalPath(p string) error {
	if p == "" {
		return NewErrorUser("file path must not be empty")
	}
	for _, seg := range strings.Split(p, "/") {
		if err := ValidateLocalPathSegment(seg); err != nil {
			return NewErrorUser(fmt.Sprintf("invalid file path %q: %s", p, err.Error()))
		}
	}
	return nil
}

// IsMetadataSegment reports whether a name resolves to the metadata directory
// on some filesystem: compared case-insensitively, ignoring trailing dots and
// spaces (Windows strips them) and the code points HFS+ ignores, and matching
// the NIPA~1 short name NTFS gives it.
func IsMetadataSegment(name string) bool {
	n := strings.ToLower(strings.TrimRight(stripHFSIgnorable(name), ". "))
	return n == MetadataDirName || n == "nipa~1"
}

func checkSegment(name string) string {
	switch {
	case name == "":
		return "empty name"
	case name == "." || name == "..":
		return "relative path segment"
	case strings.ContainsAny(name, "/\\"):
		return "contains a path separator"
	case strings.ContainsRune(name, 0):
		return "contains a NUL byte"
	}
	return ""
}

// NameFoldKey is the key under which two names in one directory collide: no
// directory may hold two entries (files and sub-directories together) with
// the same key, because Windows and default macOS filesystems compare names
// case-insensitively and macOS also ignores the Unicode composition, so such
// a tree cannot be checked out there.
//
// The key is the Unicode NFC form, case folded (cases.Fold, the full simple
// folding without a language: "ß" folds to "ss", so "Straße" and "STRASSE"
// collide; the Turkish dotted "İ" folds to "i̇", i plus U+0307, which stays
// distinct from "i"), and NFC normalised again because folding can leave a
// decomposed sequence that NFC composes ("ǰ" and "J̌" share a key). The
// Kelvin sign folds to "k", final sigma to "σ" and "ﬀ" to "ff"; the dotless
// "ı" stays itself. Invalid UTF-8 bytes are kept as they are. ASCII names
// take a fast path with the same result.
func NameFoldKey(name string) string {
	upper := false
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c >= utf8.RuneSelf {
			folder := nameFolders.Get().(*cases.Caser)
			defer nameFolders.Put(folder)
			return norm.NFC.String(folder.String(norm.NFC.String(name)))
		}
		if 'A' <= c && c <= 'Z' {
			upper = true
		}
	}
	if !upper {
		return name
	}
	return strings.ToLower(name)
}

// NameCollisionMessage starts every refusal of names in one directory that
// share a NameFoldKey, on the server and in the client.
const NameCollisionMessage = "names in one folder must differ by more than letter case or Unicode composition, or the tree cannot be checked out on Windows and macOS"

// DescribeNameCollision quotes the paths of one group of colliding names,
// joined by "and". Paths that print the same (they differ only in Unicode
// composition) are quoted with their code points escaped, so the message
// shows the difference.
func DescribeNameCollision(paths []string) string {
	quote := strconv.Quote
	seen := make(map[string]bool, len(paths))
	for _, p := range paths {
		n := norm.NFC.String(p)
		if seen[n] {
			quote = strconv.QuoteToASCII
			break
		}
		seen[n] = true
	}
	quoted := make([]string, 0, len(paths))
	for _, p := range paths {
		quoted = append(quoted, quote(p))
	}
	return strings.Join(quoted, " and ")
}

// nameFolders holds case folders: a cases.Caser is stateful and must not be
// shared between goroutines.
var nameFolders = sync.Pool{New: func() any {
	folder := cases.Fold()
	return &folder
}}

// stripHFSIgnorable drops the zero-width code points HFS+ ignores when it
// compares names, so ".n\u200cipa" cannot alias the metadata directory.
func stripHFSIgnorable(name string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 0x200c && r <= 0x200f, r >= 0x202a && r <= 0x202e, r >= 0x206a && r <= 0x206f, r == 0xfeff:
			return -1
		}
		return r
	}, name)
}

var windowsDeviceNames = func() map[string]struct{} {
	names := map[string]struct{}{"CON": {}, "PRN": {}, "AUX": {}, "NUL": {}, "CONIN$": {}, "CONOUT$": {}}
	for _, prefix := range []string{"COM", "LPT"} {
		for _, digit := range []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "\u00b9", "\u00b2", "\u00b3"} {
			names[prefix+digit] = struct{}{}
		}
	}
	return names
}()

// isWindowsDeviceName reports whether Windows maps the name to a device: the
// part before the first dot, without trailing spaces, is a reserved name.
func isWindowsDeviceName(name string) bool {
	base, _, _ := strings.Cut(name, ".")
	_, ok := windowsDeviceNames[strings.ToUpper(strings.TrimRight(base, " "))]
	return ok
}

func ValidateBranchName(name string) error {
	return validateRefName("branch", name)
}

func ValidateTagName(name string) error {
	return validateRefName("tag", name)
}

func validateRefName(kind, name string) error {
	if name == "" {
		return NewErrorUser(kind + " name must not be empty")
	}
	if name == "." || name == ".." {
		return NewErrorUser(fmt.Sprintf("invalid %s name %q", kind, name))
	}
	for _, r := range name {
		if InvalidRefNameRune(r) {
			return NewErrorUser(fmt.Sprintf("invalid %s name %q", kind, name))
		}
	}
	return nil
}

func InvalidRefNameRune(r rune) bool {
	return r == '/' || r <= 0x20 || r == 0x7f
}
