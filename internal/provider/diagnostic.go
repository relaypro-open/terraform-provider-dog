package dog

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/hashicorp/terraform-plugin-framework/diag"
)

// identifier is the planned name on create, the state ID for existing
// resources, or empty for collection requests.
func requestError(operation, resourceType, identifier string, status int, err error) diag.Diagnostic {
	summary := fmt.Sprintf("Unable to %s %s", operation, resourceType)
	if identifier != "" {
		summary += fmt.Sprintf(" %q", identifier)
	}
	detail := "Dog API request failed"
	if status > 0 {
		detail = fmt.Sprintf("Dog API returned HTTP %d", status)
		if text := http.StatusText(status); text != "" {
			detail += " " + text
		}
	}
	if err != nil {
		// The HTTP client wraps transport failures with the full request URL.
		var requestErr *url.Error
		if errors.As(err, &requestErr) {
			err = requestErr.Err
		}
		detail += ": " + err.Error()
	}
	return diag.NewErrorDiagnostic(summary, detail)
}
