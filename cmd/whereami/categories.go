package main

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/jasonbot/where-am-i/internal/api"
	"github.com/jasonbot/where-am-i/internal/taxonomy"
	"github.com/jasonbot/where-am-i/internal/where"
)

func runCategories(args []string) error {
	fs := flag.NewFlagSet("categories", flag.ExitOnError)
	q := fs.String("q", "", "search term, e.g. dive")
	parent := fs.String("parent", "", "only categories directly under this one, e.g. food_and_drink")
	basic := fs.Bool("basic", false, "only basic categories (the 298 values basic_category takes)")
	depth := fs.Int("depth", 0, "with no -q or -parent: 0 lists the 13 roots, n everything at or above depth n")
	limit := fs.Int("limit", 25, "categories to list")
	disk := fs.String("disk", cacheDir()+"/blocks", "cache directory; the taxonomy is kept in it, so prune trims it too")
	refresh := fs.Bool("refresh", false, "refetch the taxonomy first")
	_ = fs.Parse(args)

	if *refresh {
		if _, err := (taxonomy.Cache{Dir: *disk}).Refresh(context.Background()); err != nil {
			return err
		}
	}
	svc := &where.Service{TaxDir: *disk}
	req := api.CategoryRequest{Query: *q, Parent: *parent, Basic: *basic, Depth: *depth, Limit: *limit}
	req.Name = fs.Arg(0)
	res, err := svc.Categories(context.Background(), req)
	if err != nil {
		return err
	}
	fmt.Printf("taxonomy %s, %d categories\n", res.TaxonomyVersion, res.Count)
	for _, c := range res.Items {
		if req.Name != "" {
			fmt.Printf("  %s (%s)\n", c.Name, c.DisplayName)
			fmt.Printf("    path           %s\n", strings.Join(c.Path, " > "))
			fmt.Printf("    places         %d, %d at or below\n", c.Places, c.PlacesBelow)
			basic := "-"
			if c.IsBasic {
				basic = "yes"
			}
			fmt.Printf("    basic          %s\n", basic)
			if c.BasicCategory != "" {
				fmt.Printf("    rolls up to    %s\n", c.BasicCategory)
			}
			if len(c.ChildNames) > 0 {
				fmt.Printf("    children       %s\n", strings.Join(c.ChildNames, ", "))
			}
			fmt.Printf("    search         -category %s\n", c.Name)
			continue
		}
		fmt.Printf("  %-30s %-26s %9d  %s\n", trunc(c.Name, 30), trunc(c.DisplayName, 26), c.PlacesBelow, strings.Join(c.Path, " > "))
	}
	if len(res.DidYouMean) > 0 {
		fmt.Printf("  did you mean: %s\n", strings.Join(res.DidYouMean, ", "))
	}
	return nil
}
