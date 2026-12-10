package module

import (
	gocontext "context"
	"fmt"
	"math"
	"strings"
	"sync"

	"github.com/alibaba/pairec/v2/context"
	"github.com/alibaba/pairec/v2/datasource/hbase_thrift"
	"github.com/alibaba/pairec/v2/datasource/hbase_thrift/gen-go/hbase"
	"github.com/alibaba/pairec/v2/log"
	"github.com/alibaba/pairec/v2/recconf"
	"github.com/alibaba/pairec/v2/utils"
)

type ItemStateFilterHBaseThriftDao struct {
	hBaseName     string
	table         string
	itemFieldName string
	selectFields  string
	columnFamily  string
	filterParam   *FilterParam
	columns       []*hbase.TColumn
}

func NewItemStateFilterHBaseThriftDao(config recconf.FilterConfig) *ItemStateFilterHBaseThriftDao {
	dao := &ItemStateFilterHBaseThriftDao{
		hBaseName:     config.ItemStateDaoConf.HBaseName,
		table:         config.ItemStateDaoConf.HBaseTable,
		columnFamily:  config.ItemStateDaoConf.ColumnFamily,
		itemFieldName: config.ItemStateDaoConf.ItemFieldName,
		selectFields:  config.ItemStateDaoConf.SelectFields,
	}
	if len(config.FilterParams) > 0 {
		dao.filterParam = NewFilterParamWithConfig(config.FilterParams)
	}

	if dao.columnFamily != "" && dao.selectFields != "*" {
		fields := strings.Split(dao.selectFields, ",")
		for _, field := range fields {
			column := &hbase.TColumn{
				Family:    []byte(dao.columnFamily),
				Qualifier: []byte(field),
			}
			dao.columns = append(dao.columns, column)
		}
	}

	return dao
}

func (d *ItemStateFilterHBaseThriftDao) Filter(user *User, items []*Item, ctx *context.RecommendContext) (ret []*Item) {
	if len(items) == 0 {
		return
	}
	requestCount := 500
	fields := make(map[*Item]bool, len(items))
	itemMap := make(map[string][]*Item, len(items))
	uniqueKeys := make([]string, 0, len(items))
	for _, item := range items {
		key := string(item.Id)
		if len(itemMap[key]) == 0 {
			uniqueKeys = append(uniqueKeys, key)
		}
		itemMap[key] = append(itemMap[key], item)
	}

	cpuCount := utils.MaxInt(int(math.Ceil(float64(len(uniqueKeys))/float64(requestCount))), 1)
	requestCh := make(chan []string, cpuCount)
	defer close(requestCh)

	for start := 0; start < len(uniqueKeys); start += requestCount {
		end := start + requestCount
		if end > len(uniqueKeys) {
			end = len(uniqueKeys)
		}
		requestCh <- uniqueKeys[start:end]
	}

	var wg sync.WaitGroup
	var mu sync.Mutex

	mergeFunc := func(maps map[*Item]bool) {
		mu.Lock()
		for k, v := range maps {
			if v {
				fields[k] = v
			}
		}
		mu.Unlock()
	}

	userProperties := user.MakeUserFeatures2()
	for i := 0; i < cpuCount; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case keys := <-requestCh:
				fieldMap := make(map[*Item]bool, len(keys))
				var gets []*hbase.TGet
				for _, rowKey := range keys {
					for _, item := range itemMap[rowKey] {
						fieldMap[item] = true
					}
					gets = append(gets, &hbase.TGet{Row: []byte(rowKey), Columns: d.columns})
				}
				defaultCtx := gocontext.Background()
				client, _ := hbase_thrift.GetHBaseThrift(d.hBaseName)
				result, err := client.Client.GetMultiple(defaultCtx, []byte(d.table), gets)

				if err != nil {
					log.Error(fmt.Sprintf("module=ItemStateFilterHBaseThriftDao\terror=%v", err))
					// if error , not filter item
					for _, rowKey := range keys {
						for _, item := range itemMap[rowKey] {
							fieldMap[item] = true
						}
					}
					mergeFunc(fieldMap)
					return
				}
				defer hbase_thrift.PutHBaseThrift(d.hBaseName, client)

				for _, row := range result {
					properties := make(map[string]interface{}, len(row.ColumnValues))
					for _, cell := range row.ColumnValues {
						properties[string(cell.Qualifier)] = string(cell.Value)
					}
					for _, item := range itemMap[string(row.Row)] {
						if item == nil {
							continue
						}
						if d.filterParam != nil {
							ok, err := d.filterParam.EvaluateByDomainWithItem(userProperties, properties, item)
							if err != nil {
								log.Error(fmt.Sprintf("requestId=%smodule=ItemStateFilterHBaseThriftDao\tevent=EvaluateFilterParam\terror=%v", ctx.RecommendId, err))
							} else if !ok {
								fieldMap[item] = false
							}
						} else {
							fieldMap[item] = true
						}
						if len(properties) > 0 && fieldMap[item] {
							item.AddProperties(properties)
						}
					}
				}

				mergeFunc(fieldMap)
			default:
			}
		}()
	}

	wg.Wait()

	for _, item := range items {
		if fields[item] {
			ret = append(ret, item)
		}
	}
	return
}
