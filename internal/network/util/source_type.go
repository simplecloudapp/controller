package util

const (
	// SourceTypeBlueprint identifies a blueprint-backed server source.
	SourceTypeBlueprint = "blueprint"

	// SourceTypeImage identifies an image-backed server source.
	SourceTypeImage = "image"
)

// IsValidSourceType reports whether sourceType is a supported source type.
func IsValidSourceType(sourceType string) bool {
	switch sourceType {
	case SourceTypeBlueprint, SourceTypeImage:
		return true
	default:
		return false
	}
}
