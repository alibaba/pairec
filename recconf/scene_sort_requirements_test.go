package recconf

import "testing"

func TestSceneSortConfigCheck(t *testing.T) {
	tests := []struct {
		name      string
		config    string
		wantIssue string
		wantRefs  map[ModuleIndex]int
	}{
		{
			name:   "configured_named_sort",
			config: `{"SortConfs":[{"Name":"deduplicate","SortType":"DistinctIdSort"}],"SortNames":{"home":["deduplicate"]}}`,
			wantRefs: map[ModuleIndex]int{
				{Type: SortConfig{}.ModuleType(), Name: "deduplicate"}: 1,
			},
		},
		{
			name:      "same_named_filter_is_not_a_sort",
			config:    `{"FilterConfs":[{"Name":"deduplicate","FilterType":"UniqueFilter"}],"SortNames":{"home":["deduplicate"]}}`,
			wantIssue: "deduplicate (SortConf name) is not defined in SortConfs",
			wantRefs: map[ModuleIndex]int{
				{Type: FilterConfig{}.ModuleType(), Name: "deduplicate"}: 0,
			},
		},
		{
			name:   "sort_and_filter_with_same_name",
			config: `{"SortConfs":[{"Name":"shared","SortType":"DistinctIdSort"}],"FilterConfs":[{"Name":"shared","FilterType":"UniqueFilter"}],"SortNames":{"home":["shared"]}}`,
			wantRefs: map[ModuleIndex]int{
				{Type: SortConfig{}.ModuleType(), Name: "shared"}:   1,
				{Type: FilterConfig{}.ModuleType(), Name: "shared"}: 0,
			},
		},
		{
			name:      "missing_sort",
			config:    `{"SortNames":{"home":["missing"]}}`,
			wantIssue: "missing (SortConf name) is not defined in SortConfs",
		},
		{
			name:   "builtin_sort",
			config: `{"SortNames":{"home":["ItemRankScore"]}}`,
		},
		{
			name:   "empty_sort_names",
			config: `{"SortNames":{"home":[]}}`,
		},
		{
			name:   "filter_references_are_preserved",
			config: `{"FilterConfs":[{"Name":"shared","FilterType":"UniqueFilter"}],"FilterNames":{"home":["shared"]},"SortNames":{"home":[]}}`,
			wantRefs: map[ModuleIndex]int{
				{Type: FilterConfig{}.ModuleType(), Name: "shared"}: 1,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			results, err := CheckRecommendConfig(tt.config)
			if err != nil {
				t.Fatalf("CheckRecommendConfig: %v", err)
			}
			sceneIndex := ModuleIndex{Type: SceneSortConfig{}.ModuleType(), Name: "home"}
			scene, ok := results[sceneIndex]
			if !ok {
				t.Fatalf("no check result for %v", sceneIndex)
			}
			if tt.wantIssue == "" {
				if len(scene.Issues) != 0 {
					t.Errorf("scene sort issues = %v, want none", scene.Issues)
				}
			} else if len(scene.Issues) != 1 || scene.Issues[0] != tt.wantIssue {
				t.Errorf("scene sort issues = %v, want [%s]", scene.Issues, tt.wantIssue)
			}
			for index, result := range results {
				if index != sceneIndex && len(result.Issues) != 0 {
					t.Errorf("unexpected issues for %v: %v", index, result.Issues)
				}
			}
			for index, want := range tt.wantRefs {
				result, ok := results[index]
				if !ok {
					t.Errorf("no check result for %v", index)
					continue
				}
				if result.RefCount != want {
					t.Errorf("%v reference count = %d, want %d", index, result.RefCount, want)
				}
			}
		})
	}
}
