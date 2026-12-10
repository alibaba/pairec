package module

import (
	gocontext "context"
	"database/sql"
	"fmt"
	"math"
	"strconv"
	"sync"
	"time"

	"github.com/alibaba/pairec/v2/context"
	"github.com/alibaba/pairec/v2/log"
	"github.com/alibaba/pairec/v2/persist/holo"
	"github.com/alibaba/pairec/v2/recconf"
	"github.com/alibaba/pairec/v2/utils"
	"github.com/alibaba/pairec/v2/utils/sqlutil"
	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/vm"
	"github.com/goburrow/cache"
	"github.com/huandu/go-sqlbuilder"
)

var (
	requestCount = 500
)

type ItemStateFilterHologresDao struct {
	db                  *sql.DB
	table               string
	whereClause         string
	itemFieldName       string
	selectFields        string
	filterParam         *FilterParam
	defaultFieldValues  map[string]any
	mu                  sync.RWMutex
	stmtMap             map[int]*sql.Stmt
	itmCache            cache.Cache
	generateUserProgram *vm.Program
	transFunc           FeatureTransFunc
}

func NewItemStateFilterHologresDao(config recconf.FilterConfig, transFunc FeatureTransFunc) *ItemStateFilterHologresDao {
	hologres, err := holo.GetPostgres(config.ItemStateDaoConf.HologresName)
	if err != nil {
		panic(fmt.Sprintf("%v", err))
	}

	dao := &ItemStateFilterHologresDao{
		db:                 hologres.DB,
		table:              config.ItemStateDaoConf.HologresTableName,
		itemFieldName:      config.ItemStateDaoConf.ItemFieldName,
		whereClause:        config.ItemStateDaoConf.WhereClause,
		selectFields:       config.ItemStateDaoConf.SelectFields,
		stmtMap:            make(map[int]*sql.Stmt),
		defaultFieldValues: config.ItemStateDaoConf.DefaultFieldValues,
		transFunc:          transFunc,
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

func (d *ItemStateFilterHologresDao) ItemStateCache() cache.Cache {
	return d.itmCache
}

func (d *ItemStateFilterHologresDao) getStmt(key int) *sql.Stmt {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.stmtMap[key]
}

func (d *ItemStateFilterHologresDao) Filter(user *User, items []*Item, context *context.RecommendContext) (ret []*Item) {
	if len(items) == 0 {
		return
	}
	fields := make(map[*Item]bool, len(items))
	itemMap := make(map[string][]*Item, len(items))
	missKeys := make([]interface{}, 0, len(items))
	userFeatures := user.MakeUserFeatures2()
	itemKeys := generateItemKeysByCandidate(userFeatures, items, d.generateUserProgram)
	for _, item := range items {
		itemId := string(item.Id)
		if key, ok := itemKeys[item]; ok {
			itemId = key
		}
		if d.itmCache != nil {
			if attrs, ok := d.itmCache.GetIfPresent(itemId); ok {
				properties := attrs.(map[string]interface{})
				fields[item] = d.evaluateCandidate(user, item, properties, userFeatures, context)
				continue
			}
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
			// Cap the slice so padding "-1" below allocates a private backing array.
			requestCh <- missKeys[start:end:end]
		}

		var wg sync.WaitGroup
		var mu sync.Mutex

		mergeFunc := func(maps map[*Item]bool) {
			mu.Lock()
			for k, v := range maps {
				fields[k] = v
			}
			mu.Unlock()
		}
		for i := 0; i < cpuCount; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				select {
				case idlist := <-requestCh:
					fieldMap := make(map[*Item]bool, len(idlist))
					addPropertyMap := make(map[string]struct{}, len(idlist))
					markFailOpen := func() {
						for _, id := range idlist {
							for _, item := range itemMap[id.(string)] {
								fieldMap[item] = true
							}
						}
						mergeFunc(fieldMap)
					}
					builder := sqlbuilder.PostgreSQL.NewSelectBuilder()
					builder.Select(d.itemFieldName)
					if d.selectFields != "" {
						builder.Select(d.itemFieldName + "," + d.selectFields)
					}
					builder.From(d.table)
					if d.whereClause != "" {
						builder.Where(d.whereClause)
					}
					// for use stmt, adjust idlist length
					// if len(idlist) < 1000 && (len(idlist)%100 != 0) {
					// c := (len(idlist)/100+1)*100 - len(idlist)
					// for i := 0; i < c; i++ {
					// idlist = append(idlist, "-1")
					// }
					// }
					if len(idlist) < requestCount {
						c := requestCount - len(idlist)
						for i := 0; i < c; i++ {
							idlist = append(idlist, "-1")
						}
					}
					builder.Where(builder.In(d.itemFieldName, idlist...))

					sqlquery, args := builder.Build()
					stmtkey := len(idlist)
					stmt := d.getStmt(stmtkey)
					if stmt == nil {
						d.mu.Lock()
						stmt = d.stmtMap[stmtkey]
						if stmt == nil {
							stmt2, err := d.db.Prepare(sqlquery)
							if err != nil {
								log.Error(fmt.Sprintf("module=ItemStateFilterHologresDao\terror=hologres error(%v)", err))
								// if error , not filter item
								markFailOpen()
								d.mu.Unlock()
								return
							}
							d.stmtMap[stmtkey] = stmt2
							stmt = stmt2
							d.mu.Unlock()
						} else {
							d.mu.Unlock()
						}
					}

					rowsChannel := make(chan *sql.Rows, 1)
					ctx, cancel := gocontext.WithTimeout(gocontext.Background(), 200*time.Millisecond)
					defer cancel()
					// async invoke sql query
					go func() {
						rows, err := stmt.Query(args...)
						if err != nil {
							rowsChannel <- nil
							log.Error(fmt.Sprintf("module=ItemStateFilterHologresDao\terror=hologres error(%v)", err))
							return
						}

						// check query is timeout
						select {
						case <-ctx.Done():
							if rows != nil {
								rows.Close()
							}
							return
						default:
						}

						rowsChannel <- rows
						return
					}()

					var rows *sql.Rows
					select {
					case <-ctx.Done():
						log.Error(fmt.Sprintf("module=ItemStateFilterHologresDao\terror=hologres error(%v)", ctx.Err()))
						markFailOpen()
						return
					case rows = <-rowsChannel:
						if rows == nil {
							markFailOpen()
							return
						}
					}

					defer rows.Close()
					columns, err := rows.ColumnTypes()
					if err != nil {
						log.Error(fmt.Sprintf("module=ItemStateFilterHologresDao\terror=hologres error(%v)", err))
						// if error , not filter item
						markFailOpen()
						return
					}
					values := sqlutil.ColumnValues(columns)
					for rows.Next() {
						if err := rows.Scan(values...); err == nil {
							properties := make(map[string]interface{}, len(values))
							var id string
							for i, column := range columns {
								name := column.Name()
								val := values[i]
								if i == 0 {
									switch v := val.(type) {
									case *sql.NullString:
										if v.Valid {
											id = v.String
										}
									case *sql.NullInt32:
										if v.Valid {
											id = strconv.Itoa(int(v.Int32))
										}
									case *sql.NullInt64:
										id = utils.ToString(v.Int64, "")
									}
									if id == "" {
										break
									}
									continue
								}

								if value := sqlutil.ParseColumnValues(val); value != nil {
									properties[name] = value
								}
							}
							if d.itmCache != nil {
								d.itmCache.Put(id, properties)
							}
							candidates := itemMap[id]
							if len(candidates) > 0 {
								addPropertyMap[id] = struct{}{}
								for _, item := range candidates {
									if item != nil {
										fieldMap[item] = d.evaluateCandidate(user, item, properties, userFeatures, context)
									}
								}
							}
						}
					}
					// negative cache support: cache items not found in hologres
					for _, id := range idlist {
						itemId := id.(string)
						if _, ok := addPropertyMap[itemId]; !ok {
							if candidates := itemMap[itemId]; len(candidates) > 0 {
								addPropertyMap[itemId] = struct{}{}
								if d.itmCache != nil {
									d.itmCache.Put(itemId, d.defaultFieldValues)
								}
								for _, item := range candidates {
									if item != nil {
										fieldMap[item] = d.evaluateCandidate(user, item, d.defaultFieldValues, userFeatures, context)
									}
								}
							}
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

func (d *ItemStateFilterHologresDao) evaluateCandidate(user *User, item *Item, properties, userFeatures map[string]interface{}, context *context.RecommendContext) bool {
	if len(properties) > 0 {
		item.AddProperties(properties)
	}
	evalProps := properties
	if d.transFunc != nil {
		d.transFunc(user, item, context)
		evalProps = item.GetProperties()
	}
	if d.filterParam == nil {
		return true
	}
	result, err := d.filterParam.EvaluateByDomainWithItem(userFeatures, evalProps, item)
	if err != nil {
		log.Error(fmt.Sprintf("requestId=%smodule=ItemStateFilterHologresDao\tevent=EvaluateFilterParam\terror=%v", context.RecommendId, err))
		return false
	}
	return result
}
