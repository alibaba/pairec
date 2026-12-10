package module

import (
	"fmt"
	"maps"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/alibaba/pairec/v2/context"
	"github.com/alibaba/pairec/v2/log"
	"github.com/alibaba/pairec/v2/persist/fs"
	"github.com/alibaba/pairec/v2/recconf"
	"github.com/alibaba/pairec/v2/utils"
	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/vm"
	"github.com/goburrow/cache"
)

type negativeCacheEntry struct {
	values map[string]any
}

type ItemStateFilterFeatureStoreDao struct {
	fsClient            *fs.FSClient
	table               string
	itemFieldName       string
	selectFields        []string
	filterParam         *FilterParam
	itmCache            cache.Cache
	defaultFieldValues  map[string]any
	generateUserProgram *vm.Program
	transFunc           FeatureTransFunc
}

func NewItemStateFilterFeatureStoreDao(config recconf.FilterConfig, transFunc FeatureTransFunc) *ItemStateFilterFeatureStoreDao {

	fsclient, err := fs.GetFeatureStoreClient(config.ItemStateDaoConf.FeatureStoreName)
	if err != nil {
		panic(fmt.Sprintf("error=%v", err))
	}

	dao := &ItemStateFilterFeatureStoreDao{
		fsClient:           fsclient,
		table:              config.ItemStateDaoConf.FeatureStoreViewName,
		itemFieldName:      config.ItemStateDaoConf.ItemFieldName,
		selectFields:       []string{"*"},
		defaultFieldValues: config.ItemStateDaoConf.DefaultFieldValues,
		transFunc:          transFunc,
	}
	if config.ItemStateDaoConf.SelectFields != "" {
		fields := strings.Split(config.ItemStateDaoConf.SelectFields, ",")
		dao.selectFields = make([]string, 0, len(fields))
		for _, field := range fields {
			dao.selectFields = append(dao.selectFields, strings.TrimSpace(field))
		}
	}

	if config.ItemStateCacheSize > 0 {
		cacheTime := 3600
		if config.ItemStateCacheTime > 0 {
			cacheTime = config.ItemStateCacheTime
		}
		dao.itmCache = cache.New(cache.WithMaximumSize(config.ItemStateCacheSize),
			cache.WithExpireAfterWrite(time.Second*time.Duration(cacheTime)))
	}
	if len(config.FilterParams) > 0 {
		dao.filterParam = NewFilterParamWithConfig(config.FilterParams)
	}
	if config.GenerateUserDataExpr != "" {
		if p, err := expr.Compile(config.GenerateUserDataExpr, expr.AllowUndefinedVariables()); err != nil {
			panic(err)
		} else {
			dao.generateUserProgram = p
		}
	}
	return dao
}

func (d *ItemStateFilterFeatureStoreDao) ItemStateCache() cache.Cache {
	return d.itmCache
}

func (d *ItemStateFilterFeatureStoreDao) Filter(user *User, items []*Item, ctx *context.RecommendContext) (ret []*Item) {
	if len(items) == 0 {
		return
	}
	fields := make(map[*Item]bool, len(items))
	var itemMap map[string][]*Item
	var missKeys []interface{}
	if d.itmCache == nil {
		itemMap = make(map[string][]*Item, len(items))
		missKeys = make([]interface{}, 0, len(items))
	}
	userFeatures := user.MakeUserFeatures2()
	itemKeys := generateItemKeysByCandidate(userFeatures, items, d.generateUserProgram)
	restoreItemID := false
	if d.generateUserProgram != nil {
		if view := d.fsClient.GetProject().GetFeatureView(d.table); view != nil {
			if entity := d.fsClient.GetProject().GetFeatureEntity(view.GetFeatureEntityName()); entity != nil {
				restoreItemID = entity.FeatureEntityJoinid == "item_id"
			}
		}
	}
	for _, item := range items {
		itemId := string(item.Id)
		if key, ok := itemKeys[item]; ok {
			itemId = key
		}
		if d.itmCache != nil {
			if attrs, ok := d.itmCache.GetIfPresent(itemId); ok {
				var properties map[string]any
				restore := restoreItemID
				switch v := attrs.(type) {
				case negativeCacheEntry:
					// Negative entries share the default map; preserve its explicit columns.
					properties = v.values
					restore = false
				case map[string]any:
					properties = v
				}
				fields[item] = d.evaluateCandidate(user, item, properties, userFeatures, ctx, restore)
				continue
			}
		}
		if itemMap == nil {
			itemMap = make(map[string][]*Item)
		}
		if len(itemMap[itemId]) == 0 {
			missKeys = append(missKeys, itemId)
		}
		itemMap[itemId] = append(itemMap[itemId], item)
	}
	if len(missKeys) > 0 {
		cpuCount := utils.MaxInt(int(math.Ceil(float64(len(missKeys))/float64(requestCount))), 1)
		requestCh := make(chan []interface{}, cpuCount)
		defer close(requestCh)
		for start := 0; start < len(missKeys); start += requestCount {
			end := start + requestCount
			if end > len(missKeys) {
				end = len(missKeys)
			}
			requestCh <- missKeys[start:end:end]
		}
		var wg sync.WaitGroup
		var mu sync.Mutex
		mergeFunc := func(results map[*Item]bool) {
			mu.Lock()
			defer mu.Unlock()
			for item, result := range results {
				fields[item] = result
			}
		}
		for i := 0; i < cpuCount; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				select {
				case idlist := <-requestCh:
					fieldMap := make(map[*Item]bool)
					found := make(map[string]bool, len(idlist))
					featureView := d.fsClient.GetProject().GetFeatureView(d.table)
					if featureView == nil {
						log.Error(fmt.Sprintf("module=ItemStateFilterFeatureStoreDao\terror=featureView not found, table:%s", d.table))
						return
					}
					features, err := featureView.GetOnlineFeatures(idlist, d.selectFields, map[string]string{})
					if err != nil {
						// if error , not filter item
						log.Error(fmt.Sprintf("module=ItemStateFilterFeatureStoreDao\terror=%v", err))
						for _, id := range idlist {
							for _, item := range itemMap[id.(string)] {
								fieldMap[item] = true
							}
						}
						mergeFunc(fieldMap)
						return
					}
					featureEntity := d.fsClient.GetProject().GetFeatureEntity(featureView.GetFeatureEntityName())
					if featureEntity == nil {
						log.Error(fmt.Sprintf("module=ItemStateFilterFeatureStoreDao\terror=featureEntity not found, name:%s", featureView.GetFeatureEntityName()))
						return
					}
					for _, properties := range features {
						key := utils.ToString(properties[featureEntity.FeatureEntityJoinid], "")
						if key == "" || len(itemMap[key]) == 0 {
							continue
						}
						found[key] = true
						if d.itmCache != nil {
							d.itmCache.Put(key, properties)
						}
						for _, item := range itemMap[key] {
							fieldMap[item] = d.evaluateCandidate(user, item, properties, userFeatures, ctx, restoreItemID)
						}
					}
					// negative cache support: cache items not found in featurestore
					for _, id := range idlist {
						key := id.(string)
						if found[key] {
							continue
						}
						if d.itmCache != nil {
							d.itmCache.Put(key, negativeCacheEntry{values: d.defaultFieldValues})
						}
						for _, item := range itemMap[key] {
							fieldMap[item] = d.evaluateCandidate(user, item, d.defaultFieldValues, userFeatures, ctx, false)
						}
					}
					mergeFunc(fieldMap)
				default:
				}
			}()
		}
		wg.Wait()
	}
	for _, item := range items {
		if fields[item] {
			ret = append(ret, item)
		}
	}
	return
}

func (d *ItemStateFilterFeatureStoreDao) evaluateCandidate(user *User, item *Item, properties, userFeatures map[string]any, ctx *context.RecommendContext, restoreItemID bool) bool {
	if restoreItemID {
		if _, ok := properties["item_id"]; ok {
			// Restore per-candidate identity without changing the shared query row.
			properties = maps.Clone(properties)
			properties["item_id"] = string(item.Id)
		}
	}
	item.AddProperties(properties)
	if d.transFunc != nil {
		d.transFunc(user, item, ctx)
		properties = item.GetProperties()
	}
	if d.filterParam == nil {
		return true
	}
	result, err := d.filterParam.EvaluateByDomainWithItem(userFeatures, properties, item)
	if err != nil {
		log.Error(fmt.Sprintf("requestId=%smodule=ItemStateFilterFeatureStoreDao\tevent=EvaluateFilterParam\terror=%v", ctx.RecommendId, err))
	}
	return result && err == nil
}

func generateItemKeysByCandidate(userFeatures map[string]any, items []*Item, p *vm.Program) map[*Item]string {
	if p == nil {
		return nil
	}
	m := make(map[*Item]string, len(items))
	forEachItemKey(userFeatures, items, p, func(item *Item, key string) { m[item] = key })
	return m
}

func forEachItemKey(userFeatures map[string]any, items []*Item, p *vm.Program, save func(*Item, string)) {
	if p == nil {
		return
	}
	params := map[string]any{"user": userFeatures}
	for _, item := range items {
		itemFeatures := item.GetProperties()
		itemFeatures["recall_name"] = item.RetrieveId
		itemFeatures["item_id"] = string(item.Id)
		params["item"] = itemFeatures
		if output, err := expr.Run(p, params); err != nil {
			log.Error(fmt.Sprintf("module=ItemStateFilterDao\terror=generate item key data failed, params:%v, err:%v", params, err))
		} else if str := utils.ToString(output, ""); str != "" {
			save(item, str)
		} else {
			log.Error(fmt.Sprintf("module=ItemStateFilterDao\terror=output error(%v), output:%v ", err, output))
		}
	}
}
