package domain

type Framework string

const (
	FrameworkVite    Framework = "vite"
	FrameworkVue     Framework = "vue"
	FrameworkAngular Framework = "angular"
	FrameworkStatic  Framework = "static"
	FrameworkNext    Framework = "nextjs"
)

func (f Framework) Valid() bool {
	return oneOf(f, FrameworkVite, FrameworkVue, FrameworkAngular, FrameworkStatic, FrameworkNext)
}

// Routing says how page paths map to files.
type Routing string

const (
	// RoutingSPA returns the entry page for unknown page paths.
	RoutingSPA Routing = "spa"
	// RoutingMultiPage expects a file for each page.
	RoutingMultiPage Routing = "multi_page"
)

func (r Routing) Valid() bool { return oneOf(r, RoutingSPA, RoutingMultiPage) }

type PackageManager string

const (
	NPM  PackageManager = "npm"
	PNPM PackageManager = "pnpm"
	Yarn PackageManager = "yarn"
	Bun  PackageManager = "bun"
)

type ApplicationType string

const (
	ApplicationStatic ApplicationType = "static"
	// ApplicationServer cannot be deployed by the MVP.
	ApplicationServer  ApplicationType = "server"
	ApplicationUnknown ApplicationType = "unknown"
)

// ProjectSpec is what the analyzer found. An empty field means "not detected": the
// analyzer must never guess silently, so it also adds a Question or an Assumption.
type ProjectSpec struct {
	Name string `json:"name"`
	// Root, LockFile and Dockerfile are relative to the repository. Build.Output is
	// relative to Root.
	Root             string          `json:"root"`
	Framework        Framework       `json:"framework,omitzero"`
	FrameworkVersion string          `json:"frameworkVersion,omitzero"`
	Language         string          `json:"language,omitzero"`
	PackageManager   PackageManager  `json:"packageManager,omitzero"`
	LockFile         string          `json:"lockFile,omitzero"`
	Runtime          string          `json:"runtime"`
	ApplicationType  ApplicationType `json:"applicationType"`
	Routing          Routing         `json:"routing,omitzero"`
	Build            BuildCommands   `json:"build"`
	// ReferencedEnv holds names only. Values are never read.
	ReferencedEnv []string     `json:"referencedEnv"`
	Dockerfile    string       `json:"dockerfile,omitzero"`
	Assumptions   []Assumption `json:"assumptions"`
	Unresolved    []Question   `json:"unresolved"`
}

type BuildCommands struct {
	Install string `json:"install,omitzero"`
	Command string `json:"command,omitzero"`
	Output  string `json:"output,omitzero"`
}

// Field names a part of the specification that an Assumption or Question is about.
type Field string

const (
	FieldFramework       Field = "framework"
	FieldApplicationType Field = "applicationType"
	FieldRouting         Field = "routing"
	FieldTarget          Field = "target"
	FieldInstall         Field = "build.install"
	FieldCommand         Field = "build.command"
	FieldOutput          Field = "build.output"
	FieldRuntime         Field = "build.runtime"
	FieldEnv             Field = "build.env"
)

type Assumption struct {
	Field  Field  `json:"field"`
	Reason string `json:"reason"`
}

type Question struct {
	Field    Field  `json:"field"`
	Question string `json:"question"`
}

// Question returns the open question about field, or "".
func (s ProjectSpec) Question(field Field) string {
	for _, u := range s.Unresolved {
		if u.Field == field {
			return u.Question
		}
	}
	return ""
}

// CheckDeployable returns an UNSUPPORTED_PROJECT error when the MVP cannot deploy the application.
func (s ProjectSpec) CheckDeployable() error {
	if s.Framework != "" && s.ApplicationType != ApplicationServer {
		return nil
	}
	reason := s.Question(FieldFramework)
	if reason == "" {
		reason = s.Question(FieldApplicationType)
	}
	if reason == "" {
		reason = "This application cannot be deployed yet."
	}
	return &Error{
		Code: CodeUnsupportedProject, Message: reason,
		NextStep: "getSpin currently deploys static sites built with Vite, Vue, Angular, Next.js static export or plain HTML.",
	}
}
