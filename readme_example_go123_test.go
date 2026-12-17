//go:build go1.23

package endpointblank_test

// README snippets that need Go 1.23 (range over func); see
// readme_example_test.go.

import (
	"context"
	"fmt"

	"github.com/EndPointBlank/end_point_blank_go/management"
)

func readmeManagementRangeOverFunc(ctx context.Context, mgmt *management.Client) error {
	for pkg, err := range mgmt.IterAPIPackages(ctx, 0).All() {
		if err != nil {
			return err
		}
		fmt.Println(pkg.ID, pkg.Name)
	}
	return nil
}
