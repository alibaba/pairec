package feature

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/alibaba/pairec/v2/context"
	"github.com/alibaba/pairec/v2/log"
	"github.com/alibaba/pairec/v2/module"
)

// RestoreItemFeaturesTrans restores matching item features from a snapshot stored on the user.
// Batch processing decodes the array once; the instance holds no request-specific state.
type RestoreItemFeaturesTrans struct {
	featureOp
	featureSource       string
	featureStore        string
	removeFeatureSource bool
}

func (f *RestoreItemFeaturesTrans) FeatureTran(user *module.User, items []*module.Item, ctx *context.RecommendContext) {
	if user == nil {
		return
	}
	parts := strings.Split(f.featureSource, ":")
	if f.featureStore != SOURCE_ITEM || len(parts) != 2 || parts[0] != SOURCE_USER || parts[1] == "" {
		f.logError(ctx, fmt.Errorf("invalid target or source: store=%s source=%s", f.featureStore, f.featureSource))
		return
	}

	value := user.StringProperty(parts[1])
	if f.removeFeatureSource {
		// Remove the source when the batch returns, including misses and decoding failures.
		defer user.DeleteProperty(parts[1])
	}
	if value == "" || len(items) == 0 {
		return
	}

	decoder := json.NewDecoder(strings.NewReader(value))
	decoder.UseNumber()
	var records []map[string]interface{}
	if err := decoder.Decode(&records); err != nil {
		f.logError(ctx, err)
		return
	}
	var trailing interface{}
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			err = fmt.Errorf("unexpected trailing JSON value")
		}
		f.logError(ctx, err)
		return
	}
	// Validate all records before modifying any item to avoid partial restoration.
	for _, record := range records {
		if record == nil {
			f.logError(ctx, fmt.Errorf("item snapshot contains a null record"))
			return
		}
	}

	targets := make(map[module.ItemId][]*module.Item, len(items))
	for _, item := range items {
		if item != nil {
			targets[item.Id] = append(targets[item.Id], item)
		}
	}
	if len(targets) == 0 {
		return
	}
	for _, record := range records {
		id, ok := record["item_id"].(string)
		if !ok || id == "" {
			continue
		}
		matched := targets[module.ItemId(id)]
		if len(matched) == 0 {
			continue
		}
		// The decoded map belongs to this call, so convert matched fields in place.
		delete(record, "item_id")
		delete(record, "position")
		for key, value := range record {
			record[key] = convertJsonValue(value)
		}
		for _, item := range matched {
			item.AddProperties(record)
		}
		// Remove matched IDs so the first record wins; stop once all targets are matched.
		delete(targets, module.ItemId(id))
		if len(targets) == 0 {
			break
		}
	}
}

func (f *RestoreItemFeaturesTrans) logError(ctx *context.RecommendContext, err error) {
	log.Error(fmt.Sprintf("requestId=%s\tmodule=RestoreItemFeaturesTrans\tsource=%s\terror=%v", f.getRequestId(ctx), f.featureSource, err))
}
