package authorization

import "encore.app/platformconfig/app"

// Resources are exact legacy route identities, including templates for dynamic
// IDs. Deployment must verify their current policy registration before cutover.
// Missing current g2/p/g policy is a denial, never a blanket grant.
func Resource(operation app.Operation) string {
	switch operation {
	case app.CreateColumn:
		return "api/v1/dict/column"
	case app.CreateLanguage:
		return "api/v1/dict/language"
	case app.ReadEnum:
		return "api/v1/dict/enum"
	case app.ReadPage:
		return "api/v1/dict"
	case app.ReadLanguages, app.DeleteLanguage:
		return "api/v1/dict/language/:id"
	case app.DeleteColumn:
		return "api/v1/dict/column/:id"
	case app.ReadProtocols:
		return "api/v1/dict/protocol/service"
	default:
		return ""
	}
}
