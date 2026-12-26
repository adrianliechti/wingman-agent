package prompt

import (
	"bytes"
	"embed"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"text/template"

	"github.com/adrianliechti/wingman-agent/pkg/model"
)

//go:embed mode_agent.txt
var modeAgent string

//go:embed mode_plan.txt
var modePlan string

//go:embed mode_unattended.txt
var modeUnattended string

// Model variants adapt captured CLI requests to Wingman's tools and shared
// session context. See README.md for versions, retained catalog baselines,
// capture limitations, and intentional harness differences.
//
//go:embed models
var modelFS embed.FS

type Variant struct {
	Agent      string
	Plan       string
	Unattended string
}

var variants = loadVariants()

// Model prefixes with the same adapted instructions share one template.
// A dedicated directory takes precedence if a later capture diverges.
var variantRoutes = func() map[string]string {
	routes := make(map[string]string)
	for _, m := range model.Models {
		if m.AgentPrompt != "" {
			routes[model.Normalize(m.ID)] = m.AgentPrompt
		}
	}
	for name := range variants {
		routes[name] = name
	}
	return routes
}()

func loadVariants() map[string]Variant {
	result := map[string]Variant{}

	dirs, err := fs.ReadDir(modelFS, "models")

	if err != nil {
		panic(err)
	}

	for _, dir := range dirs {
		if !dir.IsDir() {
			panic("prompt: unexpected file models/" + dir.Name())
		}

		variant := Variant{Agent: modeAgent, Plan: modePlan, Unattended: modeUnattended}

		files, err := fs.ReadDir(modelFS, "models/"+dir.Name())

		if err != nil {
			panic(err)
		}

		for _, file := range files {
			data, err := fs.ReadFile(modelFS, "models/"+dir.Name()+"/"+file.Name())

			if err != nil {
				panic(err)
			}

			switch file.Name() {
			case "mode_agent.txt":
				variant.Agent = string(data)
			case "mode_plan.txt":
				variant.Plan = string(data)
			case "mode_unattended.txt":
				variant.Unattended = string(data)
			default:
				panic("prompt: unexpected file models/" + dir.Name() + "/" + file.Name())
			}
		}

		result[model.Normalize(dir.Name())] = variant
	}

	return result
}

func VariantFor(id string) Variant {
	if variant, ok := variants[variantKey(id)]; ok {
		return variant
	}

	return Variant{Agent: modeAgent, Plan: modePlan, Unattended: modeUnattended}
}

// variantKey returns the models/ directory whose prompt id uses, or "" for
// the shared fallback.
func variantKey(id string) string {
	id = model.Normalize(model.CanonicalID(id))
	if _, suffix, ok := strings.Cut(id, "/"); ok {
		id = suffix
	}
	id, _, _ = strings.Cut(id, ":")

	match := ""
	for prefix := range variantRoutes {
		if hasVariantPrefix(id, prefix) && len(prefix) > len(match) {
			match = prefix
		}
	}

	return variantRoutes[match]
}

func hasVariantPrefix(id, prefix string) bool {
	if id == prefix {
		return true
	}
	if !strings.HasPrefix(id, prefix) || len(id) == len(prefix) {
		return false
	}

	next := id[len(prefix)]
	return next == '-' || next >= '0' && next <= '9'
}

//go:embed section_environment.txt
var sectionEnvironment string

//go:embed section_git.txt
var sectionGit string

//go:embed section_memory.txt
var sectionMemory string

//go:embed section_skills.txt
var sectionSkills string

//go:embed section_project.txt
var sectionProject string

//go:embed section_code_intelligence.txt
var sectionCodeIntelligence string

//go:embed section_runtime.txt
var sectionRuntime string

//go:embed section_delegation.txt
var sectionDelegation string

//go:embed section_subagent.txt
var sectionSubagent string

//go:embed section_web.txt
var sectionWeb string

const BoundaryMarker = "--- session context ---"

type namedTemplate struct {
	title string
	tmpl  *template.Template
}

var (
	tmplProject     = namedTemplate{"Project Guidelines", template.Must(template.New("project").Parse(sectionProject))}
	tmplSkills      = namedTemplate{"Skills", template.Must(template.New("skills").Parse(sectionSkills))}
	tmplMemory      = namedTemplate{"Memory", template.Must(template.New("memory").Parse(sectionMemory))}
	tmplEnvironment = namedTemplate{"Environment", template.Must(template.New("environment").Parse(sectionEnvironment))}
	tmplGit         = namedTemplate{"Git", template.Must(template.New("git").Parse(sectionGit))}
)

var staticTemplates = []namedTemplate{tmplProject, tmplSkills, tmplMemory}

// Git is apart from the environment so that a new branch resends only itself.
var dynamicTemplates = []namedTemplate{tmplEnvironment, tmplGit}

// GitState is where the checkout stands, without anything that changes on
// every commit.
type GitState struct {
	Branch    string // Empty while HEAD is detached.
	Rebasing  string // Branch a rebase will move.
	Operation string
	Linked    bool   // A linked worktree of another checkout.
	MainRoot  string // That checkout, when it is known.
}

type SectionData struct {
	Model model.Model
	// ToolNames is the exposed catalog after configuration, mode, and role
	// filtering. Optional tool guidance is omitted when its tools are absent.
	ToolNames []string
	// EditCheck says the edit tool on offer removes files and runs a check command itself.
	EditCheck bool
	// ModeInstructions follows shared tool guidance so Plan and unattended
	// restrictions retain precedence over the model's implementation defaults.
	ModeInstructions string
	PlanMode         bool
	UnattendedMode   bool
	Date             string
	Timezone         string
	OS               string
	Arch             string
	WorkingDir       string
	Shell            string
	FileReadRoots    []string
	FileWriteRoots   []string
	ShellContext     string
	Git              *GitState
	// WorktreeOf is the shared directory when an agent has a copy of its own.
	WorktreeOf    string
	MemoryDir     string
	MemoryContent string
	Skills        string
	Instructions  string
}

func (d SectionData) HasTools(names ...string) bool {
	for _, name := range names {
		if !slices.Contains(d.ToolNames, name) {
			return false
		}
	}
	return true
}

type Section struct {
	Title   string
	Content string
}

func renderSections(templates []namedTemplate, data SectionData) []Section {
	var sections []Section

	for _, st := range templates {
		var buf bytes.Buffer

		if err := st.tmpl.Execute(&buf, data); err != nil {
			continue
		}

		if content := strings.TrimSpace(buf.String()); content != "" {
			sections = append(sections, Section{Title: st.title, Content: content})
		}
	}

	return sections
}

func BuildAgentContext(data SectionData) string {
	// Every child role, built-in or user-defined, needs to know who reads its
	// result and that the workspace is shared; role prompts do not repeat it.
	sections := []Section{{Title: "Working as a subagent", Content: renderBase(sectionSubagent, data)}}
	sections = append(sections, sharedRuntimeSections(data)...)
	sections = append(sections, renderSections([]namedTemplate{tmplProject, tmplEnvironment, tmplGit}, data)...)
	sections = append(sections, Section{Content: renderBase(data.ModeInstructions, data)})
	return composeSections(sections)
}

func sharedRuntimeSections(data SectionData) []Section {
	return []Section{
		{Title: "Wingman runtime", Content: renderBase(sectionRuntime, data)},
		{Title: "Code intelligence", Content: renderBase(sectionCodeIntelligence, data)},
		{Title: "Web research", Content: renderBase(sectionWeb, data)},
		{Title: "Delegation", Content: renderBase(sectionDelegation, data)},
	}
}

// BuildBaseInstructions composes model behavior, shared runtime policy, and
// mode restrictions. Mutable session context is appended separately to history.
func BuildBaseInstructions(base string, data SectionData) string {
	sections := []Section{{Content: renderBase(base, data)}}
	sections = append(sections, sharedRuntimeSections(data)...)
	sections = append(sections, Section{Content: renderBase(data.ModeInstructions, data)})
	return composeSections(sections)
}

func BuildSessionContextSections(data SectionData) []Section {
	sections := renderSections(staticTemplates, data)
	sections = append(sections, renderSections(dynamicTemplates, data)...)
	if mode := strings.TrimSpace(renderBase(data.ModeInstructions, data)); mode != "" {
		sections = append(sections, Section{Title: "Collaboration Mode", Content: mode})
	}
	return sections
}

func BuildSessionContext(data SectionData) string {
	return composeSections(BuildSessionContextSections(data))
}

func BuildInstructions(base string, data SectionData) string {
	var staticParts []Section
	staticParts = append(staticParts, Section{Content: BuildBaseInstructions(base, data)})
	staticParts = append(staticParts, renderSections(staticTemplates, data)...)

	dynamicParts := renderSections(dynamicTemplates, data)

	staticBlock := composeSections(staticParts)
	dynamicBlock := composeSections(dynamicParts)

	if dynamicBlock == "" {
		return staticBlock
	}
	if staticBlock == "" {
		return dynamicBlock
	}
	return staticBlock + "\n\n" + BoundaryMarker + "\n\n" + dynamicBlock
}

var baseTemplates sync.Map

func renderBase(source string, data SectionData) string {
	tmpl, ok := baseTemplates.Load(source)
	if !ok {
		parsed := template.Must(template.New("mode").Parse(source))
		tmpl, _ = baseTemplates.LoadOrStore(source, parsed)
	}

	var buf bytes.Buffer
	if err := tmpl.(*template.Template).Execute(&buf, data); err != nil {
		panic(err)
	}
	return buf.String()
}

func composeSections(sections []Section) string {
	var parts []string

	for _, section := range sections {
		content := strings.TrimSpace(section.Content)
		if content == "" {
			continue
		}

		if section.Title != "" {
			parts = append(parts, "# "+section.Title+"\n\n"+content)
			continue
		}

		parts = append(parts, content)
	}

	return strings.Join(parts, "\n\n")
}
