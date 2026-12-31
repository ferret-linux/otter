package registry

const (
	propertiesURL = "https://raw.githubusercontent.com/reynard-linux/otter/stable/images/images-properties.json"

	// ImageBuildKey is the OCI label baked into every official otter image,
	// carrying a monotonically increasing build number (see images/*.Containerfile).
	ImageBuildKey = "otter.image_build"

	// Pull-progress box sizing, fit so small terminals keep a large fraction
	// and large terminals settle toward the floor values.
	widthK      = 110.47
	widthFloor  = 0.05
	heightK     = 28.3
	heightFloor = 0.05
)

// canonical variants. "generic" is runtime-only and never appears in props.
const (
	VariantGeneric  = "generic"
	VariantFree     = "free"
	VariantNonfree  = "nonfree"
	VariantNegativo = "negativo17"
	OfficialPrefix  = "ghcr.io/reynard-linux/"
)

const (
	// StalenessNotOtterImage means imageRef does not match any entry's
	// official_image, so no build comparison applies (raw/custom refs,
	// private images of clones and restores, fallback vendor images).
	StalenessNotOtterImage StalenessState = iota
	// StalenessUnknown means the local otter.image_build label is missing
	// or unreadable.
	StalenessUnknown
	// StalenessCurrent means the local build matches the latest remote build.
	StalenessCurrent
	// StalenessBehind means the remote build is ahead of the local build.
	StalenessBehind
	// StalenessAhead means the local build is ahead of the remote build
	// (not reachable via normal use; warn only, never auto-pull).
	StalenessAhead
)
