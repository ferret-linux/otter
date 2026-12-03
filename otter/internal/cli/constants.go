package cli

const (
	rootUsageCleanup    = "Use settings.rootful by default"
	rootUsagePrivileges = "Use root privileges"
	rootUsageRootful    = "Use rootful containers"

	flagJSON                    = "json"
	flagJSONUsage               = "Output as JSON"
	flagAllManagers             = "all-managers"
	flagAllManagersUsageCleanup = "Include all installed managers"
	flagAllManagersUsageList    = "Try all installed engines"
	flagScanPath                = "scan-path"

	autodetectEscalator = "autodetect"
)

const (
	containerManagerKey contextKey = "containerManager"
	escalatorKey        contextKey = "escalator"
	planModeKey         contextKey = "planMode"
	applyJSONOKKey      contextKey = "applyJSONOK"
	planEscalatorKey    contextKey = "planEscalator"
	planReaderKey       contextKey = "planReader"
)
