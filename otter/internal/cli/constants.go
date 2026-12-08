package cli

const (
	rootUsageCleanup    = "Use settings.rootful by default"
	rootUsagePrivileges = "Use root privileges"
	rootUsageRootful    = "Use rootful containers"

	flagJSON                    = "json"
	flagName                    = "name"
	flagJSONUsage               = "Output as JSON"
	flagNoApplyUsage            = "Plan only; make no changes"
	flagAllManagers             = "all-managers"
	flagAllManagersUsageCleanup = "Include all installed managers"
	flagAllManagersUsageList    = "Try all installed engines"
	flagScanPath                = "scan-path"
)

const (
	containerManagerKey contextKey = "containerManager"
	escalatorKey        contextKey = "escalator"
	planModeKey         contextKey = "planMode"
	applyJSONOKKey      contextKey = "applyJSONOK"
	planEscalatorKey    contextKey = "planEscalator"
	planReaderKey       contextKey = "planReader"
)
