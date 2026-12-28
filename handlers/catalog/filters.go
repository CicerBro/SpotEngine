package catalog

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/categories"
	"app/search"
)

type filters struct {
	Text          string       `json:"q"`
	Field         search.Field `json:"search_in"`
	CategoryCode  string       `json:"cat"`
	Subcategories []string     `json:"subcat"`
	Unread        bool         `json:"new"`
	PerPage       int          `json:"per_page"`
	Poster        string       `json:"poster"`
	Tag           string       `json:"tag"`
}

func browseFilters(r *web.Request) (filters, error) {
	filters := filters{Field: search.Title, PerPage: 50}
	err := r.QueryInto(&filters,
		rule.Field(&filters.Text, rule.Max(512)),
		rule.Field(&filters.Field, rule.In(search.Title, search.Description, search.Both)),
		rule.Field(&filters.Poster, rule.Max(255)),
		rule.Field(&filters.Tag, rule.Max(255)),
	)
	if err != nil {
		return filters, err
	}
	filters.PerPage = min(max(filters.PerPage, 10), 100)

	// Plain repeated query keys are flattened by QueryInto.
	values := r.URL.Query()
	codes := append([]string{}, values["subcat"]...)
	codes = append(codes, values["subcat[]"]...)
	if len(codes) == 0 {
		codes = append(codes, filters.Subcategories...)
	}
	if len(codes) > 64 {
		return filters, invalidFilter("Select at most 64 filters.")
	}
	if filters.CategoryCode != "" {
		category, ok := categories.Lookup(filters.CategoryCode)
		if !ok || category.ParentCode != "" {
			return filters, invalidFilter("Select a valid category.")
		}
	}

	slices.Sort(codes)
	filters.Subcategories = slices.Compact(codes)
	for _, code := range filters.Subcategories {
		root, ok := categories.SubcategoryRoot(code)
		if !ok {
			return filters, invalidFilter("Select a valid subcategory.")
		}
		if filters.CategoryCode == "" {
			filters.CategoryCode = root
		}
		if root != filters.CategoryCode {
			return filters, invalidFilter("Choose filters from one category at a time.")
		}
	}

	return filters, nil
}

func invalidFilter(message string) error {
	return &web.Error{Status: http.StatusBadRequest, Message: message}
}

func (f filters) query() url.Values {
	values := url.Values{}
	if f.Text != "" {
		values.Set("q", f.Text)
	}
	if f.Field != search.Title {
		values.Set("search_in", string(f.Field))
	}
	if f.CategoryCode != "" {
		values.Set("cat", f.CategoryCode)
	}
	if len(f.Subcategories) > 0 {
		values["subcat"] = f.Subcategories
	}
	if f.Unread {
		values.Set("new", "1")
	}
	if f.PerPage != 50 {
		values.Set("per_page", strconv.Itoa(f.PerPage))
	}
	if f.Poster != "" {
		values.Set("poster", f.Poster)
	}
	if f.Tag != "" {
		values.Set("tag", f.Tag)
	}

	return values
}
