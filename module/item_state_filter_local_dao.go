package module

import (
	"fmt"

	"github.com/alibaba/pairec/v2/context"
	"github.com/alibaba/pairec/v2/log"
	"github.com/alibaba/pairec/v2/recconf"
)

// ItemStateFilterLocalDao evaluates FilterParams against the properties items
// already carry, without querying any datasource. It is selected when no
// adapter is configured, mirroring the EmptyFeatureDao convention of
// NewFeatureDao: the filter then only applies local conditions (including the
// score/item_id/recall_name builtins) and optional Features transforms.
type ItemStateFilterLocalDao struct {
	filterParam *FilterParam
	transFunc   FeatureTransFunc
}

func NewItemStateFilterLocalDao(config recconf.FilterConfig, f FeatureTransFunc) *ItemStateFilterLocalDao {
	dao := &ItemStateFilterLocalDao{
		transFunc: f,
	}
	if len(config.FilterParams) > 0 {
		dao.filterParam = NewFilterParamWithConfig(config.FilterParams)
	}
	return dao
}

func (d *ItemStateFilterLocalDao) Filter(user *User, items []*Item, ctx *context.RecommendContext) (ret []*Item) {
	userFeatures := user.MakeUserFeatures2()
	ret = make([]*Item, 0, len(items))
	for _, item := range items {
		if d.transFunc != nil {
			d.transFunc(user, item, ctx)
		}
		if d.filterParam == nil {
			ret = append(ret, item)
			continue
		}
		result, err := d.filterParam.EvaluateByDomainWithItemInPlace(userFeatures, item.GetProperties(), item)
		if err != nil {
			log.Error(fmt.Sprintf("requestId=%s\tmodule=ItemStateFilterLocalDao\tevent=EvaluateFilterParam\terror=%v", ctx.RecommendId, err))
		} else if result {
			ret = append(ret, item)
		}
	}
	return
}