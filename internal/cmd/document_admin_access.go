package cmd

import (
	"context"

	"github.com/Dynatrace/dtctl/internal/auth"
	"github.com/Dynatrace/dtctl/internal/config"
	"github.com/Dynatrace/dtctl/internal/resources/document"
)

// listDocuments lists documents and, when --admin-access is what the API
// refused, replaces the bare 403 with one that says which gate to check.
func listDocuments(h *document.Handler, filters document.DocumentFilters, cfg *config.Config) (*document.DocumentList, error) {
	list, err := h.List(filters)
	if err != nil && filters.AdminAccess && isPermissionDenied(err) {
		return nil, adminAccessDenied(err, cfg, auth.DocumentAdminScope, "list documents with --admin-access")
	}
	return list, err
}

// listDocumentsPage lists documents for a get list verb. When the invocation
// pages (--limit, or agent mode's default page) it fetches only the page it
// prints, from where --page-key left off, and reports the next one; otherwise
// it fetches the whole list.
func listDocumentsPage(ctx context.Context, h *document.Handler, filters document.DocumentFilters, cfg *config.Config) (*document.DocumentList, error) {
	start, limit, ok := listPageRequest(ctx)
	if !ok {
		return listDocuments(h, filters, cfg)
	}
	page, err := h.ListPage(ctx, filters, start, limit)
	if err != nil {
		if filters.AdminAccess && isPermissionDenied(err) {
			return nil, adminAccessDenied(err, cfg, auth.DocumentAdminScope, "list documents with --admin-access")
		}
		return nil, err
	}
	total := page.TotalCount
	serveListPage(ctx, page.Next, &total, len(page.Documents))
	return &document.DocumentList{Documents: page.Documents, TotalCount: page.TotalCount}, nil
}
