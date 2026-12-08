package root

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/we-promise/sure-cli/internal/api"
)

func newCategoriesCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "categories", Short: "Categories"}

	var page, perPage int
	var rootsOnly bool
	var parentID string
	list := &cobra.Command{
		Use:   "list",
		Short: "List categories",
		Run: func(cmd *cobra.Command, args []string) {
			q := url.Values{}
			addPagingQuery(q, page, perPage)
			if rootsOnly {
				q.Set("roots_only", "true")
			}
			if parentID != "" {
				q.Set("parent_id", parentID)
			}
			printGet(pathWithQuery("/api/v1/categories", q))
		},
	}
	addPagingFlags(list, &page, &perPage)
	list.Flags().BoolVar(&rootsOnly, "roots-only", false, "return root categories only")
	list.Flags().StringVar(&parentID, "parent-id", "", "filter by parent category id")
	cmd.AddCommand(list)

	cmd.AddCommand(&cobra.Command{
		Use:   "show <id>",
		Short: "Show category",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			printGet(fmt.Sprintf("/api/v1/categories/%s", url.PathEscape(args[0])))
		},
	})

	cmd.AddCommand(newCategoriesCreateCmd())

	return cmd
}

type categoryCreateOpts struct {
	Name     string
	Color    string
	Icon     string
	ParentID string
	Apply    bool
}

// categoryHexColorRE matches the same format the Category model enforces:
// `/\A#[0-9A-Fa-f]{6}\z/`. Validating client-side gives fast feedback before
// the upstream 422.
var categoryHexColorRE = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

func buildCategoryCreatePayload(o categoryCreateOpts) (map[string]any, error) {
	name := strings.TrimSpace(o.Name)
	if name == "" {
		return nil, fmt.Errorf("--name is required")
	}
	if o.Color == "" {
		return nil, fmt.Errorf("--color is required (Sure's Category validates its presence)")
	}
	if !categoryHexColorRE.MatchString(o.Color) {
		return nil, fmt.Errorf("--color must be a #RRGGBB hex color, got %q", o.Color)
	}
	// Send the trimmed value — otherwise `--name "  Food  "` passes presence
	// validation here but the surrounding whitespace leaks into the payload
	// and would clash with the upstream uniqueness check against "Food".
	cat := map[string]any{
		"name":  name,
		"color": o.Color,
	}
	if o.Icon != "" {
		// Upstream maps :icon -> :lucide_icon in category_params; send the
		// original key so server-side handling remains the single source of truth.
		cat["icon"] = o.Icon
	}
	if o.ParentID != "" {
		cat["parent_id"] = o.ParentID
	}
	return map[string]any{"category": cat}, nil
}

func newCategoriesCreateCmd() *cobra.Command {
	var o categoryCreateOpts
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a category (default dry-run; use --apply to execute)",
		Run: func(cmd *cobra.Command, args []string) {
			payload, err := buildCategoryCreatePayload(o)
			if err != nil {
				failValidation(err)
			}
			dispatchWrite(o.Apply, "POST", "/api/v1/categories", payload)
		},
	}
	cmd.Flags().StringVar(&o.Name, "name", "", "category name (required, unique within family)")
	cmd.Flags().StringVar(&o.Color, "color", "", "hex color (#RRGGBB, required)")
	cmd.Flags().StringVar(&o.Icon, "icon", "", "lucide icon name (optional; upstream auto-suggests one if omitted)")
	cmd.Flags().StringVar(&o.ParentID, "parent-id", "", "parent category id (must belong to your family)")
	cmd.Flags().BoolVar(&o.Apply, "apply", false, "execute the create (otherwise dry-run)")
	return cmd
}

func newMerchantsCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "merchants", Short: "Merchants"}

	// Sure returns every merchant as a bare array; it has no pagination.
	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List merchants (family merchants plus provider merchants on accessible transactions)",
		Run: func(cmd *cobra.Command, args []string) {
			printGet(merchantsPath)
		},
	})

	cmd.AddCommand(&cobra.Command{
		Use:   "show <id>",
		Short: "Show merchant",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			printGet(merchantsPath + "/" + url.PathEscape(args[0]))
		},
	})
	cmd.AddCommand(newMerchantsImportCmd())
	return cmd
}

const merchantsPath = "/api/v1/merchants"

func newMerchantsImportCmd() *cobra.Command {
	var file string
	var apply bool
	cmd := &cobra.Command{
		Use:   "import",
		Short: "Create family merchants from a CSV (default dry-run; use --apply to execute)",
		Long: "Uploads a CSV to POST /api/v1/merchants. Columns: name (required), color and website_url (optional).\n" +
			"Names that already exist are skipped. The response reports {imported, skipped, merchants}.",
		Run: func(cmd *cobra.Command, args []string) {
			failValidation(validateMerchantsImportFile(file))
			u := upload{FilePath: file}
			if !apply {
				printDryRun("POST", merchantsPath, u.dryRunBody())
				return
			}
			var res any
			r, err := u.send(api.New(), merchantsPath, &res)
			respond(r, err, res)
		},
	}
	cmd.Flags().StringVar(&file, "file", "", "path to the merchants CSV (required)")
	cmd.Flags().BoolVar(&apply, "apply", false, "execute the import (otherwise dry-run)")
	return cmd
}

// validateMerchantsImportFile requires a .csv file: Sure checks the part's
// content type against Import::ALLOWED_CSV_MIME_TYPES by exact match, and
// the CLI derives it from the extension.
func validateMerchantsImportFile(file string) error {
	if file == "" {
		return errors.New("--file is required")
	}
	if !strings.EqualFold(filepath.Ext(file), ".csv") {
		return fmt.Errorf("--file must be a .csv file, got %q", filepath.Base(file))
	}
	_, err := regularFile("file", file)
	return err
}

type tagWriteOpts struct {
	Name  string
	Color string
	Apply bool
}

func newTagsCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "tags", Short: "Tags"}

	// Sure renders every tag in one unpaginated array.
	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List tags",
		Run: func(cmd *cobra.Command, args []string) {
			printGet("/api/v1/tags")
		},
	})

	cmd.AddCommand(&cobra.Command{
		Use:   "show <id>",
		Short: "Show tag",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			printGet(fmt.Sprintf("/api/v1/tags/%s", url.PathEscape(args[0])))
		},
	})
	cmd.AddCommand(newTagsCreateCmd())
	cmd.AddCommand(newTagsUpdateCmd())
	cmd.AddCommand(newTagsDeleteCmd())
	return cmd
}

func newTagsCreateCmd() *cobra.Command {
	var o tagWriteOpts
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create tag (default dry-run; use --apply to execute)",
		Run: func(cmd *cobra.Command, args []string) {
			payload, err := buildTagCreatePayload(o)
			if err != nil {
				failValidation(err)
			}
			dispatchWrite(o.Apply, "POST", "/api/v1/tags", payload)
		},
	}
	cmd.Flags().StringVar(&o.Name, "name", "", "tag name (required)")
	cmd.Flags().StringVar(&o.Color, "color", "", "hex color")
	cmd.Flags().BoolVar(&o.Apply, "apply", false, "execute the create (otherwise dry-run)")
	return cmd
}

func newTagsUpdateCmd() *cobra.Command {
	var o tagWriteOpts
	cmd := &cobra.Command{
		Use:   "update <id>",
		Short: "Update tag (default dry-run; use --apply to execute)",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			payload, err := buildTagUpdatePayload(o)
			if err != nil {
				failValidation(err)
			}
			dispatchWrite(o.Apply, "PATCH", fmt.Sprintf("/api/v1/tags/%s", url.PathEscape(args[0])), payload)
		},
	}
	cmd.Flags().StringVar(&o.Name, "name", "", "tag name")
	cmd.Flags().StringVar(&o.Color, "color", "", "hex color")
	cmd.Flags().BoolVar(&o.Apply, "apply", false, "execute the update (otherwise dry-run)")
	return cmd
}

func newTagsDeleteCmd() *cobra.Command {
	var apply bool
	cmd := &cobra.Command{
		Use:   "delete <id>",
		Short: "Delete tag (default dry-run; use --apply to execute)",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			dispatchWrite(apply, "DELETE", fmt.Sprintf("/api/v1/tags/%s", url.PathEscape(args[0])), nil)
		},
	}
	cmd.Flags().BoolVar(&apply, "apply", false, "execute the delete (otherwise dry-run)")
	return cmd
}

func buildTagCreatePayload(o tagWriteOpts) (map[string]any, error) {
	if o.Name == "" {
		return nil, fmt.Errorf("--name is required")
	}
	tag := map[string]any{"name": o.Name}
	if o.Color != "" {
		tag["color"] = o.Color
	}
	return map[string]any{"tag": tag}, nil
}

func buildTagUpdatePayload(o tagWriteOpts) (map[string]any, error) {
	tag := map[string]any{}
	if o.Name != "" {
		tag["name"] = o.Name
	}
	if o.Color != "" {
		tag["color"] = o.Color
	}
	if len(tag) == 0 {
		return nil, fmt.Errorf("no fields provided to update")
	}
	return map[string]any{"tag": tag}, nil
}

func newRulesCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "rules", Short: "Rules"}

	var page, perPage int
	var resourceType, active string
	list := &cobra.Command{
		Use:   "list",
		Short: "List rules",
		Run: func(cmd *cobra.Command, args []string) {
			q := url.Values{}
			addPagingQuery(q, page, perPage)
			if resourceType != "" {
				q.Set("resource_type", resourceType)
			}
			if active != "" {
				q.Set("active", active)
			}
			printGet(pathWithQuery("/api/v1/rules", q))
		},
	}
	addPagingFlags(list, &page, &perPage)
	list.Flags().StringVar(&resourceType, "resource-type", "", "resource type filter")
	list.Flags().StringVar(&active, "active", "", "active filter: true|false|1|0")
	cmd.AddCommand(list)

	cmd.AddCommand(&cobra.Command{
		Use:   "show <id>",
		Short: "Show rule",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			printGet(fmt.Sprintf("/api/v1/rules/%s", url.PathEscape(args[0])))
		},
	})

	return cmd
}

func newRuleRunsCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "rule-runs", Short: "Rule runs"}

	var page, perPage int
	var ruleID, status, executionType, startExecutedAt, endExecutedAt string
	list := &cobra.Command{
		Use:   "list",
		Short: "List rule runs",
		Run: func(cmd *cobra.Command, args []string) {
			q := url.Values{}
			addPagingQuery(q, page, perPage)
			if ruleID != "" {
				q.Set("rule_id", ruleID)
			}
			if status != "" {
				q.Set("status", status)
			}
			if executionType != "" {
				q.Set("execution_type", executionType)
			}
			if startExecutedAt != "" {
				q.Set("start_executed_at", startExecutedAt)
			}
			if endExecutedAt != "" {
				q.Set("end_executed_at", endExecutedAt)
			}
			printGet(pathWithQuery("/api/v1/rule_runs", q))
		},
	}
	addPagingFlags(list, &page, &perPage)
	list.Flags().StringVar(&ruleID, "rule-id", "", "rule id filter")
	list.Flags().StringVar(&status, "status", "", "status filter: pending|success|failed")
	list.Flags().StringVar(&executionType, "execution-type", "", "execution type filter: manual|scheduled|immediate")
	list.Flags().StringVar(&startExecutedAt, "start-executed-at", "", "start executed timestamp (ISO 8601)")
	list.Flags().StringVar(&endExecutedAt, "end-executed-at", "", "end executed timestamp (ISO 8601)")
	cmd.AddCommand(list)

	cmd.AddCommand(&cobra.Command{
		Use:   "show <id>",
		Short: "Show rule run",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			printGet(fmt.Sprintf("/api/v1/rule_runs/%s", url.PathEscape(args[0])))
		},
	})

	return cmd
}

func addPagingFlags(cmd *cobra.Command, page, perPage *int) {
	cmd.Flags().IntVar(page, "page", 1, "page number")
	cmd.Flags().IntVar(perPage, "per-page", 25, fmt.Sprintf("items per page, 1 to %d", api.MaxPerPage))
}

// addPagingQuery sets page and per_page, failing validation outside the
// range Sure serves: given more than 100 rows a page, some endpoints serve
// 100 and others 25.
func addPagingQuery(q url.Values, page, perPage int) {
	addPageQuery(q, page)
	if perPage < 1 || perPage > api.MaxPerPage {
		failValidation(fmt.Errorf("--per-page must be between 1 and %d, got %d", api.MaxPerPage, perPage))
	}
	q.Set("per_page", strconv.Itoa(perPage))
}

// addPageQuery sets page, failing validation below 1. Lists with a fixed page
// size (chats) take only this.
func addPageQuery(q url.Values, page int) {
	if page < 1 {
		failValidation(fmt.Errorf("--page must be 1 or more, got %d", page))
	}
	q.Set("page", strconv.Itoa(page))
}

// addRepeatedQuery appends q[key][]=v for each non-empty v, Rails' array
// parameter form.
func addRepeatedQuery(q url.Values, key string, values []string) {
	for _, v := range values {
		if v != "" {
			q.Add(key+"[]", v)
		}
	}
}

func pathWithQuery(path string, q url.Values) string {
	if encoded := q.Encode(); encoded != "" {
		return path + "?" + encoded
	}
	return path
}

func printGet(path string) {
	client := api.New()
	var res any
	r, err := client.Get(path, &res)
	respond(r, err, res)
}

func printPost(path string, body any) {
	client := api.New()
	var res any
	r, err := client.Post(path, body, &res)
	respond(r, err, res)
}

func printPatch(path string, body any) {
	client := api.New()
	var res any
	r, err := client.Patch(path, body, &res)
	respond(r, err, res)
}

// printDelete sends DELETE path. Sure answers some deletes (tags, chats,
// transaction splits) with 204 and no body: data then names the path
// deleted, which in a nested route does not end in the id.
func printDelete(path string) {
	client := api.New()
	var res any
	r, err := client.Delete(path, &res)
	if err == nil && r != nil && r.StatusCode() == http.StatusNoContent {
		res = map[string]any{"path": path, "deleted": true}
	}
	respond(r, err, res)
}

// dispatchWrite is the canonical entry point for write commands that share the
// dry-run-by-default pattern. When apply is false it prints the dry-run
// envelope; otherwise it dispatches to the matching print* helper. Only POST,
// PATCH, and DELETE are supported — adding a new method requires extending the
// switch deliberately rather than silently no-oping.
func dispatchWrite(apply bool, method, path string, body any) {
	if !apply {
		printDryRun(method, path, body)
		return
	}
	switch method {
	case "POST":
		printPost(path, body)
	case "PATCH":
		printPatch(path, body)
	case "DELETE":
		printDelete(path)
	default:
		panic("dispatchWrite: unsupported HTTP method " + method)
	}
}

func printDryRun(method, path string, body any) {
	request := map[string]any{
		"method": method,
		"path":   path,
	}
	if body != nil {
		request["body"] = body
	}
	printEnvelope(map[string]any{"dry_run": true, "request": request}, nil)
}
