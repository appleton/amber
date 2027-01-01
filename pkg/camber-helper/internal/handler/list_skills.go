package handler

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/tliron/glsp"
	"gopkg.in/yaml.v3"

	protocol "github.com/appleton/camber/pkg/camber-helper/gopls/pkg/protocol"
	"github.com/appleton/camber/pkg/common/userconfig"

	"github.com/appleton/camber/pkg/common/stringutil"
)

type ListSkillsParams struct{}

type SkillSummary struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Location    string `json:"location"`
	DirPath     string `json:"dir_path"`
}

type ListSkillsOutput struct {
	Skills []SkillSummary `json:"skills"`
}

func (h *CamberHandler) listSkillsHandler(_ context.Context, _ *ListSkillsParams, _ *glsp.Context) (*ListSkillsOutput, error) {
	return &ListSkillsOutput{Skills: installedSkills(h.workspaceFolderPaths())}, nil
}

// installedSkills is camber/listSkills's discovery over the user skill roots
// and those of workspacePaths; the skills.list control action shares it.
func installedSkills(workspacePaths []string) []SkillSummary {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		homeDir = ""
	}
	return discoverSkills(skillRoots(homeDir, userconfig.Directory(), workspacePaths))
}

// agentSkillCatalog renders the installed skills for the host context.
// Entries are JSON so workspace-authored text cannot close the surrounding tag.
func agentSkillCatalog(workspacePath, prompt string) string {
	var workspacePaths []string
	if workspacePath != "" {
		workspacePaths = []string{workspacePath}
	}
	return renderSkillCatalog(installedSkills(workspacePaths), prompt)
}

const (
	maxSkillDescriptionBytes = 512
	maxSkillCatalogBytes     = 16 * 1024
)

var skillMention = regexp.MustCompile(`\$([a-zA-Z0-9_][a-zA-Z0-9_.-]*)`)

func renderSkillCatalog(skills []SkillSummary, prompt string) string {
	const header = "\nSkills installed in Amber (this list replaces any earlier one). When the user explicitly writes $name, use the provider's skill if it has that name. Otherwise read and follow the listed file at path before starting. Resolve relative paths from that file's directory.\n"
	mentioned := make(map[string]bool)
	for _, match := range skillMention.FindAllStringSubmatch(prompt, -1) {
		mentioned[strings.TrimRight(match[1], ".")] = true
	}

	type catalogEntry struct {
		skill     *SkillSummary
		line      []byte
		requested bool
	}
	entries := make([]catalogEntry, 0, len(skills))
	totalBytes, requestedBytes := len(header), len(header)
	for i := range skills {
		skill := &skills[i]
		line, _ := json.Marshal(map[string]string{
			"name":        skill.Name,
			"path":        filepath.Join(skill.DirPath, "SKILL.md"),
			"description": stringutil.TruncateUTF8(skill.Description, maxSkillDescriptionBytes),
		})
		requested := mentioned[skill.Name]
		entries = append(entries, catalogEntry{skill: skill, line: line, requested: requested})
		totalBytes += len(line) + 1
		if requested {
			requestedBytes += len(line) + 1
		}
	}

	// Keep the digest stable when all entries fit.
	if totalBytes > maxSkillCatalogBytes && requestedBytes > len(header) {
		sort.SliceStable(entries, func(i, j int) bool {
			return entries[i].requested && !entries[j].requested
		})
	}

	var catalog strings.Builder
	catalog.WriteString(header)
	for _, entry := range entries {
		line := entry.line
		if entry.requested && requestedBytes > maxSkillCatalogBytes {
			line, _ = json.Marshal(map[string]string{
				"name": entry.skill.Name,
				"path": filepath.Join(entry.skill.DirPath, "SKILL.md"),
			})
		}
		if catalog.Len()+len(line)+1 > maxSkillCatalogBytes {
			continue
		}
		catalog.Write(line)
		catalog.WriteByte('\n')
	}
	if catalog.Len() == len(header) {
		return ""
	}
	return catalog.String()
}

func (h *CamberHandler) workspaceFolderPaths() []string {
	folders := h.GetWorkspaceFolders()
	workspacePaths := make([]string, 0, len(folders))
	for _, folder := range folders {
		if workspacePath := protocol.DocumentURI(folder.URI).Path(); workspacePath != "" {
			workspacePaths = append(workspacePaths, workspacePath)
		}
	}
	return workspacePaths
}

// skillRoots lists the shared ~/.agents root (where `amber skill setup`
// installs by default) and Claude-compatible roots alongside camber ones because the
// assistant ships Claude agents whose skills live under `.claude`. Within each
// level the Claude root comes first so a amber skill wins a name collision,
// and user roots come before workspace roots so workspace skills win overall.
func skillRoots(homeDir, configDir string, workspacePaths []string) []skillRoot {
	roots := make([]skillRoot, 0, 4*len(workspacePaths)+5)
	if homeDir != "" {
		roots = append(roots, skillRoot{
			dir:      filepath.Join(homeDir, ".agents", "skills"),
			location: "user",
		}, skillRoot{
			dir:      filepath.Join(homeDir, ".claude", "skills"),
			location: "user",
		})
	}
	if configDir != "" {
		roots = append(roots, skillRoot{
			dir:      filepath.Join(configDir, "poolside", "skills"),
			location: "user",
		}, skillRoot{
			dir:      filepath.Join(configDir, "camber", "skills"),
			location: "user",
		}, skillRoot{
			dir:      filepath.Join(configDir, "amber", "skills"),
			location: "user",
		})
	}
	for _, workspacePath := range workspacePaths {
		roots = append(roots, skillRoot{
			dir:      filepath.Join(workspacePath, ".claude", "skills"),
			location: "workspace",
		})
		roots = append(roots, skillRoot{
			dir:      filepath.Join(workspacePath, ".poolside", "skills"),
			location: "workspace",
		}, skillRoot{
			dir:      filepath.Join(workspacePath, ".camber", "skills"),
			location: "workspace",
		}, skillRoot{
			dir:      filepath.Join(workspacePath, ".amber", "skills"),
			location: "workspace",
		})
	}
	return roots
}

type skillRoot struct {
	dir      string
	location string
}

type skillFrontmatter struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
}

const maxSkillFrontmatterBytes = 64 * 1024

func discoverSkills(roots []skillRoot) []SkillSummary {
	byName := make(map[string]SkillSummary)
	for _, root := range roots {
		entries, err := os.ReadDir(root.dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			dirPath := filepath.Join(root.dir, entry.Name())
			if !isSkillDirectory(root, dirPath) {
				continue
			}
			frontmatter, ok := readSkillFrontmatter(filepath.Join(dirPath, "SKILL.md"))
			if !ok {
				continue
			}
			byName[strings.ToLower(frontmatter.Name)] = SkillSummary{
				Name:        frontmatter.Name,
				Description: frontmatter.Description,
				Location:    root.location,
				DirPath:     dirPath,
			}
		}
	}

	skills := make([]SkillSummary, 0, len(byName))
	for _, skill := range byName {
		skills = append(skills, skill)
	}
	sort.Slice(skills, func(i, j int) bool {
		return strings.ToLower(skills[i].Name) < strings.ToLower(skills[j].Name)
	})
	return skills
}

// isSkillDirectory accepts a symlinked skill directory only in user roots,
// which the user controls (a common setup links a skills repository into each
// agent's folder). Workspace roots come from repositories, so a link there
// could point anywhere on disk and is still rejected. SKILL.md itself must be
// a regular file in either case.
func isSkillDirectory(root skillRoot, dirPath string) bool {
	info, err := os.Lstat(dirPath)
	if err != nil {
		return false
	}
	if info.Mode()&os.ModeSymlink != 0 {
		if root.location != "user" {
			return false
		}
		info, err = os.Stat(dirPath)
		if err != nil {
			return false
		}
	}
	return info.IsDir()
}

func readSkillFrontmatter(path string) (skillFrontmatter, bool) {
	pathInfo, err := os.Lstat(path)
	if err != nil || !pathInfo.Mode().IsRegular() {
		return skillFrontmatter{}, false
	}

	file, err := os.Open(path)
	if err != nil {
		return skillFrontmatter{}, false
	}
	defer file.Close()

	openedInfo, err := file.Stat()
	if err != nil || !openedInfo.Mode().IsRegular() || !os.SameFile(pathInfo, openedInfo) {
		return skillFrontmatter{}, false
	}

	scanner := bufio.NewScanner(io.LimitReader(file, maxSkillFrontmatterBytes+1))
	scanner.Buffer(make([]byte, 4096), maxSkillFrontmatterBytes)
	if !scanner.Scan() || strings.TrimSpace(scanner.Text()) != "---" {
		return skillFrontmatter{}, false
	}

	var yamlText strings.Builder
	bytesRead := len(scanner.Bytes()) + 1
	for scanner.Scan() {
		bytesRead += len(scanner.Bytes()) + 1
		if bytesRead > maxSkillFrontmatterBytes {
			return skillFrontmatter{}, false
		}
		if strings.TrimSpace(scanner.Text()) == "---" {
			return parseSkillFrontmatter(yamlText.String())
		}
		yamlText.Write(scanner.Bytes())
		yamlText.WriteByte('\n')
	}
	return skillFrontmatter{}, false
}

func parseSkillFrontmatter(data string) (skillFrontmatter, bool) {
	var frontmatter skillFrontmatter
	if err := yaml.Unmarshal([]byte(data), &frontmatter); err != nil {
		return skillFrontmatter{}, false
	}
	frontmatter.Name = strings.TrimSpace(frontmatter.Name)
	frontmatter.Description = strings.TrimSpace(frontmatter.Description)
	if frontmatter.Name == "" {
		return skillFrontmatter{}, false
	}
	return frontmatter, true
}
