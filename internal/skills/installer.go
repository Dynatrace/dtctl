// Package skills provides installation and management of AI coding assistant
// skill files for dtctl. It copies the embedded skill directory (SKILL.md +
// references/) to the appropriate agent-specific location following the
// agentskills.io open standard.
package skills

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Dynatrace/dtctl/internal/aidetect"
	dtctlskill "github.com/Dynatrace/dtctl/skills/dtctl"
)

// Agent represents a supported AI coding assistant.
type Agent struct {
	// Name is the canonical identifier (e.g. "claude", "copilot").
	Name string
	// DisplayName is the human-readable name (e.g. "Claude Code").
	DisplayName string
	// ProjectPath is the relative path from the project root for project-local install.
	// This points to the skill *directory* (e.g. ".claude/skills/dtctl").
	ProjectPath string
	// GlobalPath is the relative path from the user's home directory for global install.
	// Empty means global install is not supported.
	// This points to the skill *directory* (e.g. ".claude/skills/dtctl").
	GlobalPath string
	// EnvVar is the environment variable used to detect this agent.
	EnvVar string
	// DetectName is the name returned by aidetect.Detect() for this agent.
	DetectName string
}

// CrossClientAgent is a pseudo-agent representing the cross-client shared
// directory defined by the agentskills.io convention. Skills installed here
// are automatically discovered by any agent that scans ~/.agents/skills/ or
// <project>/.agents/skills/.
var CrossClientAgent = Agent{
	Name:        "cross-client",
	DisplayName: "Cross-Client (agentskills.io)",
	ProjectPath: filepath.Join(".agents", "skills", "dtctl"),
	GlobalPath:  filepath.Join(".agents", "skills", "dtctl"),
	EnvVar:      "",
	DetectName:  "",
}

// agents is the registry of all supported AI coding assistants.
// All agents follow the agentskills.io standard: <client>/skills/<name>/SKILL.md
var agents = []Agent{
	{
		Name:        "claude",
		DisplayName: "Claude Code",
		ProjectPath: filepath.Join(".claude", "skills", "dtctl"),
		GlobalPath:  filepath.Join(".claude", "skills", "dtctl"),
		EnvVar:      "CLAUDECODE",
		DetectName:  "claude-code",
	},
	{
		Name:        "codex",
		DisplayName: "OpenAI Codex CLI",
		ProjectPath: filepath.Join(".codex", "skills", "dtctl"),
		GlobalPath:  filepath.Join(".codex", "skills", "dtctl"),
		EnvVar:      "CODEX",
		DetectName:  "codex",
	},
	{
		Name:        "copilot",
		DisplayName: "GitHub Copilot",
		ProjectPath: filepath.Join(".github", "skills", "dtctl"),
		GlobalPath:  filepath.Join(".copilot", "skills", "dtctl"),
		EnvVar:      "GITHUB_COPILOT",
		DetectName:  "github-copilot",
	},
	{
		Name:        "cursor",
		DisplayName: "Cursor",
		ProjectPath: filepath.Join(".cursor", "skills", "dtctl"),
		GlobalPath:  "",
		EnvVar:      "CURSOR_AGENT",
		DetectName:  "cursor",
	},
	{
		Name:        "kiro",
		DisplayName: "Kiro",
		ProjectPath: filepath.Join(".kiro", "skills", "dtctl"),
		GlobalPath:  "",
		EnvVar:      "KIRO",
		DetectName:  "kiro",
	},
	{
		Name:        "junie",
		DisplayName: "Junie",
		ProjectPath: filepath.Join(".junie", "skills", "dtctl"),
		GlobalPath:  filepath.Join(".junie", "skills", "dtctl"),
		EnvVar:      "JUNIE",
		DetectName:  "junie",
	},
	{
		Name:        "opencode",
		DisplayName: "OpenCode",
		ProjectPath: filepath.Join(".opencode", "skills", "dtctl"),
		GlobalPath:  filepath.Join(".config", "opencode", "skills", "dtctl"),
		EnvVar:      "OPENCODE",
		DetectName:  "opencode",
	},
	{
		Name:        "openclaw",
		DisplayName: "OpenClaw",
		ProjectPath: filepath.Join("skills", "dtctl"),
		GlobalPath:  filepath.Join(".openclaw", "workspace", "skills", "dtctl"),
		EnvVar:      "OPENCLAW",
		DetectName:  "openclaw",
	},
}

// InstallResult describes the outcome of an install operation.
type InstallResult struct {
	Agent    Agent
	Path     string
	Global   bool
	Replaced bool
}

// StatusResult describes the current installation state for an agent.
type StatusResult struct {
	Agent     Agent
	Installed bool
	Path      string
	Global    bool
}

// SupportedAgents returns the list of all supported agent names
// (excluding the cross-client pseudo-agent).
func SupportedAgents() []string {
	names := make([]string, len(agents))
	for i, a := range agents {
		names[i] = a.Name
	}
	return names
}

// AllAgents returns the full agent registry (excluding the cross-client
// pseudo-agent).
func AllAgents() []Agent {
	return agents
}

// FindAgent looks up an agent by canonical name. Also matches "cross-client".
func FindAgent(name string) (Agent, bool) {
	if name == CrossClientAgent.Name {
		return CrossClientAgent, true
	}
	for _, a := range agents {
		if a.Name == name {
			return a, true
		}
	}
	return Agent{}, false
}

// DetectAgent uses aidetect to find the current agent and maps it to our registry.
func DetectAgent() (Agent, bool) {
	info := aidetect.Detect()
	if !info.Detected {
		return Agent{}, false
	}
	for _, a := range agents {
		if a.DetectName == info.Name {
			return a, true
		}
	}
	return Agent{}, false
}

// skillFileName is the SKILL.md filename used for installation checks.
const skillFileName = "SKILL.md"

// Install copies the embedded skill directory (SKILL.md + references/) into
// the agent's skill directory. If global is true, it installs to the user's
// home directory; otherwise to the project root (baseDir). It returns an
// error if the directory already exists and overwrite is false.
// A project-local install refuses to write through a symlink, which a
// repository could ship; links under the home directory are the user's own
// (see openDest).
func Install(agent Agent, baseDir string, global bool, overwrite bool) (*InstallResult, error) {
	skillDir, err := resolvePath(agent, baseDir, global)
	if err != nil {
		return nil, err
	}
	dest, rel, closeDest, err := openDest(agent, baseDir, global, true)
	if err != nil {
		return nil, fmt.Errorf("failed to open %s: %w", baseDir, err)
	}
	defer closeDest()

	// Check every destination path before writing or removing anything, so
	// a refused link leaves no partial install behind.
	if err := preflight(dtctlskill.Content, dest, rel); err != nil {
		return nil, err
	}
	skillFile := filepath.Join(skillDir, skillFileName)
	replaced := false
	if _, err := dest.Lstat(filepath.Join(rel, skillFileName)); err == nil {
		if !overwrite {
			return nil, fmt.Errorf("skill file already exists at %s (use --force to overwrite)", skillFile)
		}
		replaced = true
	}

	// Remove existing skill directory if replacing, to avoid stale files
	if replaced {
		if err := dest.RemoveAll(rel); err != nil {
			return nil, fmt.Errorf("failed to remove existing skill directory %s: %w", skillDir, err)
		}
	}

	// Copy the entire embedded filesystem to the skill directory
	if err := copyEmbeddedFS(dtctlskill.Content, dest, rel); err != nil {
		return nil, fmt.Errorf("failed to install skill files: %w", err)
	}

	return &InstallResult{
		Agent:    agent,
		Path:     skillDir,
		Global:   global,
		Replaced: replaced,
	}, nil
}

// skillDest is where Install writes: the host disk for a global install, the
// project root for a project-local one.
type skillDest interface {
	refuseSymlinks(name string) error
	Lstat(name string) (fs.FileInfo, error)
	MkdirAll(name string, perm fs.FileMode) error
	RemoveAll(name string) error
	WriteFile(name string, data []byte, perm fs.FileMode) error
}

type projectDest struct{ *os.Root }

func (d projectDest) refuseSymlinks(name string) error { return refuseSymlinks(d.Root, name) }

type homeDest struct{}

func (homeDest) refuseSymlinks(string) error                       { return nil }
func (homeDest) Lstat(name string) (fs.FileInfo, error)            { return os.Lstat(name) }
func (homeDest) MkdirAll(name string, perm fs.FileMode) error      { return os.MkdirAll(name, perm) }
func (homeDest) RemoveAll(name string) error                       { return os.RemoveAll(name) }
func (homeDest) WriteFile(n string, b []byte, p fs.FileMode) error { return os.WriteFile(n, b, p) }

func refuseSymlinks(root *os.Root, rel string) error {
	prefix := ""
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if part == "" || part == "." {
			continue
		}
		prefix = filepath.Join(prefix, part)
		info, err := root.Lstat(prefix)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("checking %s: %w", filepath.Join(root.Name(), prefix), err)
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("refusing to follow the symbolic link %s", filepath.Join(root.Name(), prefix))
		}
	}
	return nil
}

// openDest picks where the skill files of a location are written or removed,
// and the path of the skill directory within it. A project-local location,
// or a global one whose parent reaches into the project (when the project is
// the home directory, or ~/.claude links into the checkout, say), is reached
// through an os.Root at baseDir and refuses symlinks, which a repository
// could ship. Links elsewhere under the home directory are the user's own (a
// dotfile manager, say) and are followed.
//
// The skill directory itself is never resolved: if it is a symlink, removing
// it removes the link, not what it points to. A global install refuses a
// skill directory that leads into the project, since it would write through
// the project's links.
func openDest(agent Agent, baseDir string, global, install bool) (skillDest, string, func(), error) {
	rel := filepath.Clean(agent.ProjectPath)
	if global {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, "", nil, fmt.Errorf("failed to determine home directory: %w", err)
		}
		inside, ok := insideBase(baseDir, home, agent.GlobalPath)
		if !ok {
			globalDir := filepath.Join(home, agent.GlobalPath)
			if _, enters := reachBase(baseDir, globalDir); enters {
				// The parent is outside the project, so the skill directory
				// itself leads into it. Through a symlink, an uninstall only
				// removes the link; a real directory is the project itself,
				// which neither install nor uninstall may touch.
				info, err := os.Lstat(globalDir)
				isLink := err == nil && info.Mode()&fs.ModeSymlink != 0
				if install || !isLink {
					return nil, "", nil, fmt.Errorf("refusing to use %s: it leads into the project directory %s",
						globalDir, baseDir)
				}
			}
			return homeDest{}, globalDir, func() {}, nil
		}
		rel = inside
	}
	root, err := os.OpenRoot(baseDir)
	if err != nil {
		return nil, "", nil, err
	}
	return projectDest{root}, rel, func() { root.Close() }, nil
}

// insideBase reports the path of home/globalPath relative to baseDir when its
// parent reaches into baseDir (see reachBase). The last component, the skill
// directory, is kept as it is: a symlink there is judged, or removed, as a
// link.
func insideBase(baseDir, home, globalPath string) (string, bool) {
	parent, ok := reachBase(baseDir, filepath.Join(home, filepath.Dir(globalPath)))
	if !ok {
		return "", false
	}
	return filepath.Join(parent, filepath.Base(globalPath)), true
}

// reachBase reports the path of p relative to baseDir when p reaches into
// baseDir. The path is resolved one component at a time, following symlinks,
// and judged at the first point where it enters baseDir: the rest lies inside
// the checkout, so it is left for the project's symlink checks rather than
// followed. A path that never enters baseDir is outside.
func reachBase(baseDir, p string) (string, bool) {
	base, err := os.Stat(baseDir)
	if err != nil {
		return "", false
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	hops := 0
	_, rel, ok := locate(base, p, &hops)
	return rel, ok
}

// maxLinkHops bounds the symlinks locate follows, so a link loop ends.
const maxLinkHops = 255

// locate resolves the absolute path p one component at a time, following
// symlinks, and stops as soon as the resolved prefix lies within the
// directory base. It then returns the location's path relative to base and
// true. Otherwise it returns the resolved path and false. Components that do
// not exist are joined as they are.
func locate(base fs.FileInfo, p string, hops *int) (string, string, bool) {
	vol := filepath.VolumeName(p)
	cur := vol + string(filepath.Separator)
	parts := strings.Split(filepath.ToSlash(p[len(vol):]), "/")
	// enter reports where cur followed by rest lies within base, if it does.
	enter := func(rest []string) (string, string, bool) {
		if rel, ok := relWithin(base, cur); ok {
			return "", filepath.Join(append([]string{rel}, rest...)...), true
		}
		return filepath.Join(append([]string{cur}, rest...)...), "", false
	}
	for i, part := range parts {
		if _, rel, ok := enter(parts[i:]); ok {
			return "", rel, true
		}
		switch part {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, part)
		info, err := os.Lstat(next)
		if err != nil {
			// Nothing below a missing component exists either.
			return enter(parts[i:])
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			cur = next
			continue
		}
		*hops++
		target, err := os.Readlink(next)
		if err != nil || *hops > maxLinkHops {
			return enter(parts[i:])
		}
		if !filepath.IsAbs(target) {
			// Not filepath.Join: it would clean "link/.." lexically, while
			// the walk resolves the link first, as the kernel does.
			target = cur + string(filepath.Separator) + target
		}
		resolved, rel, inside := locate(base, target, hops)
		if inside {
			return "", filepath.Join(append([]string{rel}, parts[i+1:]...)...), true
		}
		cur = resolved
	}
	return enter(nil)
}

// relWithin reports the path of dir relative to the directory base when dir
// is base or lies below it. dir holds no symlinks (locate resolved them), so
// its ancestors are compared with base as files rather than as strings: the
// same directory can be spelled differently, as with Windows short names
// (RUNNER~1) or a case-insensitive file system.
func relWithin(base fs.FileInfo, dir string) (string, bool) {
	for anc := dir; ; {
		if info, err := os.Stat(anc); err == nil && os.SameFile(info, base) {
			rel, err := filepath.Rel(anc, dir)
			return rel, err == nil
		}
		parent := filepath.Dir(anc)
		if parent == anc {
			return "", false
		}
		anc = parent
	}
}

// preflight checks every path the embedded skill would occupy below rel in
// dest, so Install refuses a symlink before it writes or removes anything.
func preflight(embeddedFS fs.FS, dest skillDest, rel string) error {
	if err := dest.refuseSymlinks(rel); err != nil {
		return err
	}
	return fs.WalkDir(embeddedFS, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == "." || filepath.Ext(path) == ".go" {
			return nil
		}
		return dest.refuseSymlinks(filepath.Join(rel, path))
	})
}

// copyEmbeddedFS copies all files from the embedded filesystem to destDir
// in dest, preserving the directory structure.
func copyEmbeddedFS(embeddedFS fs.FS, dest skillDest, destDir string) error {
	return fs.WalkDir(embeddedFS, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		// Skip the embed.go file (it's Go source, not skill content)
		if filepath.Ext(path) == ".go" {
			return nil
		}

		destPath := filepath.Join(destDir, path)
		if err := dest.refuseSymlinks(destPath); err != nil {
			return err
		}

		if d.IsDir() {
			return dest.MkdirAll(destPath, 0o755)
		}

		data, err := fs.ReadFile(embeddedFS, path)
		if err != nil {
			return fmt.Errorf("reading %s: %w", path, err)
		}

		dir := filepath.Dir(destPath)
		if err := dest.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("creating directory %s: %w", dir, err)
		}

		return dest.WriteFile(destPath, data, 0o644)
	})
}

// Uninstall removes installed skill directories. It checks both project-local
// and global locations and removes any that exist. Returns the paths that were
// successfully removed. If some removals fail, the successfully removed paths
// are still returned alongside the error.
func Uninstall(agent Agent, baseDir string) ([]string, error) {
	var removed []string
	var errs []string

	// Check project-local.
	projectDir := filepath.Join(baseDir, agent.ProjectPath)
	if present, err := removeAt(agent, baseDir, false); err != nil {
		errs = append(errs, fmt.Sprintf("failed to remove %s: %v", projectDir, err))
	} else if present {
		removed = append(removed, projectDir)
	}

	// Check global, unless it resolves to the project-local location (the
	// project is the home directory, or a link below home leads into it):
	// that one was handled (or refused) above.
	if agent.GlobalPath != "" {
		home, err := os.UserHomeDir()
		if err != nil {
			errs = append(errs, fmt.Sprintf("failed to determine home directory: %v", err))
		} else if rel, ok := insideBase(baseDir, home, agent.GlobalPath); !ok || rel != filepath.Clean(agent.ProjectPath) {
			globalDir := filepath.Join(home, agent.GlobalPath)
			if present, err := removeAt(agent, baseDir, true); err != nil {
				errs = append(errs, fmt.Sprintf("failed to remove %s: %v", globalDir, err))
			} else if present {
				removed = append(removed, globalDir)
			}
		}
	}

	if len(errs) > 0 {
		return removed, fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return removed, nil
}

// removeAt removes the skill directory of a location, chosen and guarded as
// Install would write it (see openDest), and reports whether it existed.
func removeAt(agent Agent, baseDir string, global bool) (bool, error) {
	dest, rel, closeDest, err := openDest(agent, baseDir, global, false)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer closeDest()
	return removeBelow(dest, rel)
}

// removeBelow removes rel in dest and reports whether it existed. A path
// that is missing, or runs through a regular file, is not installed; any
// other error is returned rather than mistaken for absence.
func removeBelow(dest skillDest, rel string) (bool, error) {
	if err := dest.refuseSymlinks(filepath.Dir(rel)); err != nil {
		return false, err
	}
	if _, err := dest.Lstat(rel); err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return false, nil
		}
		return false, err
	}
	return true, dest.RemoveAll(rel)
}

// Status checks the installation state for a given agent.
func Status(agent Agent, baseDir string) *StatusResult {
	// Check project-local first — look for SKILL.md inside the skill directory
	projectDir := filepath.Join(baseDir, agent.ProjectPath)
	skillFile := filepath.Join(projectDir, skillFileName)
	if _, err := os.Stat(skillFile); err == nil {
		return &StatusResult{
			Agent:     agent,
			Installed: true,
			Path:      projectDir,
			Global:    false,
		}
	}

	// Check global (best-effort: if home dir lookup fails, treat as not installed)
	if agent.GlobalPath != "" {
		if home, err := os.UserHomeDir(); err == nil {
			globalDir := filepath.Join(home, agent.GlobalPath)
			globalSkillFile := filepath.Join(globalDir, skillFileName)
			if _, err := os.Stat(globalSkillFile); err == nil {
				return &StatusResult{
					Agent:     agent,
					Installed: true,
					Path:      globalDir,
					Global:    true,
				}
			}
		}
	}

	return &StatusResult{
		Agent:     agent,
		Installed: false,
	}
}

// StatusAll checks installation state for all supported agents and the
// cross-client location.
func StatusAll(baseDir string) []*StatusResult {
	results := make([]*StatusResult, 0, len(agents)+1)
	results = append(results, Status(CrossClientAgent, baseDir))
	for _, a := range agents {
		results = append(results, Status(a, baseDir))
	}
	return results
}

// resolvePath determines the absolute path for the skill directory.
func resolvePath(agent Agent, baseDir string, global bool) (string, error) {
	if global {
		if agent.GlobalPath == "" {
			return "", fmt.Errorf("%s does not support global installation", agent.DisplayName)
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("failed to determine home directory: %w", err)
		}
		return filepath.Join(home, agent.GlobalPath), nil
	}
	return filepath.Join(baseDir, agent.ProjectPath), nil
}
