package recconf

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"

	"github.com/alibaba/pairec/v2/config"
)

var (
	Config      *RecommendConfig
	adapterName = "json"
	//pairecConfigAdapterName = "pairec_config"
)

const (
	DaoConf_Adapter_Mysql        = "mysql"
	DaoConf_Adapter_Redis        = "redis"
	DaoConf_Adapter_TableStore   = "tablestore"
	DaoConf_Adapter_HBase        = "hbase"
	DaoConf_Adapter_Hologres     = "hologres"
	DataSource_Type_Kafka        = "kafka"
	DataSource_Type_Datahub      = "datahub"
	DataSource_Type_ClickHouse   = "clickhouse"
	DataSource_Type_BE           = "be"
	DataSource_Type_Lindorm      = "lindorm"
	DataSource_Type_HBase_Thrift = "hbase_thrift"
	DataSource_Type_FeatureStore = "featurestore"
	DataSource_Type_RecallEngine = "recallengine"
	Datasource_Type_Graph        = "graph"

	BE_RecallType_X2I        = "x2i_recall"
	BE_RecallType_Vector     = "vector_recall"
	BE_RecallType_MultiMerge = "multi_merge_recall"

	RecallEngine_RecallType_X2I    = "x2i"
	RecallEngine_RecallType_Vector = "vector"
	RecallEngine_RecallType_Random = "random"
	//BE_RecallType_MultiMerge = "multi_merge_recall"
)

func init() {
	Config = newRecommendConfig()
}

type RecommendConfig struct {
	RunMode                   string // Run Mode: daily | product
	Region                    string
	ListenConf                ListenConfig
	UserFeatureConfs          map[string]SceneFeatureConfig
	FeatureConfs              map[string]SceneFeatureConfig
	SortNames                 map[string][]string
	FilterNames               map[string][]string
	AlgoConfs                 []AlgoConfig
	RecallConfs               []RecallConfig
	FilterConfs               []FilterConfig
	BeFilterConfs             []BeFilterConfig
	SortConfs                 []SortConfig
	RedisConfs                map[string]RedisConfig
	MysqlConfs                map[string]MysqlConfig
	ClickHouseConfs           map[string]ClickHouseConfig
	HologresConfs             map[string]HologresConfig
	LindormConfs              map[string]LindormConfig
	GraphConfs                map[string]GraphConfig
	FeatureStoreConfs         map[string]FeatureStoreConfig
	FeatureViewCacheConfs     map[string]FeatureViewCacheConfig
	FeatureCacheConfs         map[string]FeatureCacheConfig
	KafkaConfs                map[string]KafkaConfig
	SlsConfs                  map[string]SlsConfig
	DatahubConfs              map[string]DatahubConfig
	BEConfs                   map[string]BEConfig
	RecallEngineConfs         map[string]REConfig
	Ha3EngineConfs            map[string]Ha3EngineConfig
	OpenSearchConfs           map[string]OpenSearchConfig
	HBaseConfs                map[string]HBaseConfig
	HBaseThriftConfs          map[string]HBaseThriftConfig
	TableStoreConfs           map[string]TableStoreConfig
	SceneConfs                map[string]map[string]CategoryConfig
	RankConf                  map[string]RankConfig
	LogConf                   LogConfig
	ABTestConf                ABTestConfig
	CallBackConfs             map[string]CallBackConfig
	EmbeddingConfs            map[string]EmbeddingConfig
	GeneralRankConfs          map[string]GeneralRankConfig
	ColdStartGeneralRankConfs map[string]ColdStartGeneralRankConfig
	ColdStartRankConfs        map[string]ColdStartRankConfig
	DPPConf                   []DPPSortConfig
	DebugConfs                map[string]DebugConfig
	FeatureLogConfs           map[string]FeatureLogConfig
	PipelineConfs             map[string][]PipelineConfig
	PrometheusConfig          PrometheusConfig
	UserDefineConfs           json.RawMessage
}
type ListenConfig struct {
	HttpAddr string
	HttpPort int
}
type PrometheusConfig struct {
	Enable              bool
	Subsystem           string
	PushGatewayURL      string
	PushGatewayToken    string
	PushGatewayUsername string
	PushGatewayPassword string
	PushIntervalSecs    int
	Job                 string
	ReqDurBuckets       []float64
	ReqSizeBuckets      []float64
	RespSizeBuckets     []float64
	// PushGatewayUseAliyunCredential enables dynamic basic auth for the push gateway,
	// sourced from the Alibaba Cloud default credential chain (env / ECS RAM role /
	// OIDC, etc.), and supports STS temporary credentials. When true, it takes
	// precedence over PushGatewayUsername/Password and PushGatewayToken.
	PushGatewayUseAliyunCredential bool
}
type DaoConfig struct {
	Adapter             string
	AdapterType         string
	RedisName           string
	RedisPrefix         string
	RedisDataType       string
	RedisFieldType      string
	RedisDefaultKey     string
	RedisValueDelimeter string
	MysqlName           string
	MysqlTable          string
	Config              string
	TableStoreName      string
	TableStoreTableName string
	HBasePrefix         string
	HBaseName           string
	HBaseTable          string
	ColumnFamily        string
	Qualifier           string

	ItemIdField    string
	ItemScoreField string

	// hologres
	HologresName      string
	HologresTableName string

	// clickhouse
	ClickHouseName      string
	ClickHouseTableName string

	// be engine
	BeName               string
	BizName              string
	BeRecallName         string
	BeTableName          string
	BeExposureUserIdName string
	BeExposureItemIdName string

	// feature store
	FeatureStoreName       string
	FeatureStoreModelName  string
	FeatureStoreEntityName string
	FeatureStoreViewName   string

	// feature view cache
	FeatureViewCacheName string // reference to FeatureViewCacheConfs key; when set, read from local scan cache

	// graph
	GraphName  string
	InstanceId string
	TableName  string
	UserNode   string
	ItemNode   string
	Edge       string
	// lindorm
	LindormTableName string
	LindormName      string

	// recall engine
	RecallEngineName      string
	RecallEngineTableName string
}
type SceneFeatureConfig struct {
	FeatureLoadConfs []FeatureLoadConfig
	AsynLoadFeature  bool
}
type FeatureLoadConfig struct {
	FeatureDaoConf FeatureDaoConfig
	Features       []FeatureConfig
}
type BeRTCntFieldConfig struct {
	FieldNames []string
	// if not set, Delims is empty string by default
	// which indicates it is single value with no delimiter
	Delims []string
	// if not set, Alias is set to FieldNames[0] by default
	Alias string
}
type FeatureDaoConfig struct {
	DaoConfig
	NoUsePlayTimeField bool
	// FeatureAsyncLoad use async goroutine to load feature
	FeatureAsyncLoad        bool
	FeatureKey              string
	FeatureAppendKey        string
	FeatureStore            string // user or item
	UserFeatureKeyName      string
	ItemFeatureKeyName      string
	TimestampFeatureKeyName string
	EventFeatureKeyName     string
	PlayTimeFeatureKeyName  string
	TsFeatureKeyName        string
	UserSelectFields        string
	ItemSelectFields        string
	FeatureType             string // per feature type has different way of build
	SequenceLength          int
	SequenceName            string
	SequenceEvent           string
	SequenceDelim           string
	// SequencePlayTime filter event by as least play time
	// like play event need to large than 10s, so set value is "play:10000", timeunit is ms
	// if has  more than one event to filter, use ';' as delim , like "play:10000;read:50000"
	SequencePlayTime         string
	SequenceOfflineTableName string
	// SequenceDimFields fetch other dimension fields from db
	SequenceDimFields string

	BeItemFeatureKeyName      string
	BeTimestampFeatureKeyName string
	BeEventFeatureKeyName     string
	BePlayTimeFeatureKeyName  string

	BeIsHomeField string
	// separate by , if combined by multiple fields separate by :
	// [depreciated], please set BeRTCntFieldInfo.FieldNames instead
	BeRTCntFields    string
	BeRTCntFieldInfo []BeRTCntFieldConfig
	BeRTTable        string

	RTCntWins     string
	RTCntMaxKey   int
	RTCntWinDelay int

	OutRTCntFeaPattern     string
	OutHomeRTCntFeaPattern string

	// [depreciated], please set BeRTCntFieldInfo.Alias instead
	OutRTCntFieldAlias string
	OutRTCntWinNames   string
	OutEventName       string

	// CacheFeaturesName When use UserFeatureConfs, can cache load features to the user cacheFeatures map.
	// Only valid when FeatureStore = user
	CacheFeaturesName string

	// LoadFromCacheFeaturesName load features from user cacheFeatures map
	// Only valid when FeatureStore = user
	LoadFromCacheFeaturesName string

	// FeatureCacheName references a process-wide, on-demand cache in FeatureCacheConfs.
	// The named definition owns the data source, fields, options and cache policy.
	// The DAO must still set FeatureStore, and it must match the named cache scope.
	// FeatureAppendKey and duplicate data-source settings are not supported.
	FeatureCacheName string

	// CacheSize cache featrue data size
	CacheSize int
	//CacheTime cache featrue data time in second
	CacheTime int

	FeatureStoreOptions FeatureStoreOptionsConfig
}
type FeatureStoreOptionsConfig struct {
	DlrmHSTU bool
	// HardSearch warms up filtered sequences asynchronously instead of reading them online.
	// Only supported for user features backed by FeatureDB sequence feature views.
	HardSearch bool
}
type FeatureConfig struct {
	FeatureType         string
	FeatureName         string
	FeatureSource       string
	FeatureValue        string
	FeatureStore        string // user or item
	RemoveFeatureSource bool   // delete feature source
	Normalizer          string
	Expression          string
}

type AlgoConfig struct {
	Name          string
	Type          string
	EasConf       EasConfig
	VectorConf    VectorConfig
	MilvusConf    MilvusConfig
	LookupConf    LookupConfig
	SeldonConf    SeldonConfig
	TFservingConf TFservingConfig
	PAIModelConf  PAIModelConfig
}

type PAIModelConfig struct {
	APIKey     string
	Model      string
	Timeout    int
	Region     string
	RetryTimes int // Additional attempts after a failed call; zero disables retries.
}

type PIDControllerConfig struct {
	TargetSampleCount      int // 每请求调控目标抽样数，非正值使用默认50，可被实验参数覆盖
	AllocateExperimentWise bool
	DefaultKp              float64
	DefaultKi              float64
	DefaultKd              float64
	AheadMinutes           int
	MembershipCacheSeconds int
	IntegralMin            float64
	IntegralMax            float64
	IntegralThreshold      float64
	ErrThreshold           float64
	ErrDiscount            float64
	MinExpTraffic          float64
	FreezeMinutes          int
}

type LookupConfig struct {
	FieldName string
}

type EasConfig struct {
	Processor        string
	Url              string
	Auth             string
	EndpointType     string
	SignatureName    string
	Timeout          int
	RetryTimes       int
	ResponseFuncName string
	Outputs          []string
	ModelName        string
}
type TFservingConfig struct {
	Url              string
	SignatureName    string
	Timeout          int
	RetryTimes       int
	ResponseFuncName string
	Outputs          []string
}
type SeldonConfig struct {
	Url              string
	ResponseFuncName string
}
type VectorConfig struct {
	ServerAddress string
	Timeout       int64
}
type MilvusConfig struct {
	ServerAddress string
	Timeout       int64
}
type RecallConfig struct {
	Name           string
	RecallType     string
	RecallCount    int
	RecallAlgo     string
	VectorAlgoType string
	ItemType       string
	CacheAdapter   string
	CacheConfig    string
	CachePrefix    string
	CacheTime      int // cache time by seconds
	Triggers       []TriggerConfig

	HologresVectorConf       HologresVectorConfig
	BeVectorConf             BeVectorConfig
	MilvusVectorConf         MilvusVectorConfig
	UserCollaborativeDaoConf UserCollaborativeDaoConfig
	ItemCollaborativeDaoConf ItemCollaborativeDaoConfig
	EnableMultipleItemId     bool
	MultipleItemIdDelimiter  string
	User2ItemDaoConf         User2ItemDaoConfig
	UserTopicDaoConf         UserTopicDaoConfig
	DaoConf                  DaoConfig
	VectorDaoConf            VectorDaoConfig
	ColdStartDaoConf         ColdStartDaoConfig
	RealTimeUser2ItemDaoConf RealTimeUser2ItemDaoConfig
	UserFeatureConfs         []FeatureLoadConfig // get user features

	// be recall config
	BeConf         BeConfig
	GraphConf      GraphConf
	OpenSearchConf OpenSearchConf

	// recall engine config
	RecallEngineConf RecallEngineConfig

	Ha3ChatRecallConf      Ha3ChatRecallConfig
	Ha3KnowledgeVectorConf *Ha3KnowledgeVectorConfig
	GenRecConf             GenRecConfig
	FilterParams           []FilterParamConfig
	// ItemFilterParams should only hold item conditions. ColdStartRecall on
	// featurestore evaluates them while loading item features, so items not
	// matching never enter the item cache and cost nothing per request. Written
	// the same way as FilterParams, expressions included.
	ItemFilterParams []FilterParamConfig
}

// GenRecConfig holds the sampling and filter parameters for GenRec recall.
// All user properties are still sent in PB, mirroring the EasyRec rank path.
type GenRecConfig struct {
	BeamWidth         int      // sampling_params.beam_width, used when DynamicBeamWidths is empty
	DynamicBeamWidths []int    // custom_params.dynamic_beam_widths, takes precedence over BeamWidth
	SidCount          int      // sampling_params.n; zero omits n only in dynamic beam mode
	MaxNewTokens      int      // sampling_params.max_new_tokens, SID depth of the model
	FilterFeatures    []string // User feature names sent in custom_params; empty disables filter parameter forwarding
}

type Ha3ChatRecallConfig struct {
	EngineName      string
	IndexName       string
	ItemIdField     string
	DefaultField    string
	TitleField      string
	CategoryField   string
	CategoriesField string
	ContentField    string
	TagsField       string
	Analyzer        string
	PriceField      string
	DistinctConf    *Ha3ChatDistinctConfig
	SearchGoodsConf *SearchGoodsConfig
}

type SearchGoodsConfig struct {
	ToolDescription       string
	ParameterDescriptions map[string]string // Descriptions for the built-in search parameters.
	DropPreferredOnEmpty  bool
	ConstraintParams      []SearchConstraintConfig // Deprecated: retained to reject obsolete configurations explicitly.
	ToolParams            []SearchToolParamConfig
}

type SearchToolParamConfig struct {
	Name                     string
	Kind                     string
	Field                    string
	KnowledgeField           string
	Values                   []string
	ValueMapping             map[string][]string
	ParentParam              string
	Description              string
	Required                 bool `json:"Required,omitempty"`
	FillMissingFromKnowledge bool `json:"FillMissingFromKnowledge,omitempty"`
}

type SearchConstraintConfig struct {
	Name        string
	Kind        string
	Field       string
	Description string
	Values      map[string][]string
	EqualValues map[string]map[string]string
}

type Ha3ChatDistinctConfig struct {
	Default *Ha3ChatDistinctRuleConfig
}

type Ha3ChatDistinctRuleConfig struct {
	DistKey      string
	DistCount    int
	DistTimes    int
	Reserved     *bool
	MaxItemCount int
}

type Ha3KnowledgeVectorConfig struct {
	EngineName         string
	FeatureStoreName   string
	LLMConfigName      string
	IndexName          string
	VectorIndexName    string
	EmbeddingDelimiter string
	KnowledgeIDField   string
	KnowledgeTypeField string
	KnowledgeTypes     []string
	ValueField         string
	CategoryField      string
	TopK               int
	SearchTimeout      int
	QueryTemplate      string
	ModelFields        []KnowledgeModelFieldConfig
}

type KnowledgeModelFieldConfig struct {
	Name      string
	Field     string
	Separator string
}

type GraphConf struct {
	GraphName   string
	ItemId      string
	QueryString string
	Params      []string
}

type OpenSearchConf struct {
	OpenSearchName string
	AppName        string
	ItemId         string
	RequestParams  map[string]any
	Params         []string
}

type BeConfig struct {
	Count             int
	BeName            string
	BizName           string
	BeRecallType      string
	RecallNameMapping map[string]RecallNameMappingConfig
	BeRecallParams    []BeRecallParam
	BeFilterNames     []string
	BeABParams        map[string]interface{}
}
type RecallEngineConfig struct {
	Count              int
	RecallEngineName   string // recall engine name (datasource name)
	ServiceName        string
	VersionName        string
	RecallNameMapping  map[string]RecallNameMappingConfig
	RecallEngineParams []RecallEngineParam
	UserFeatures       []string
	FilterNames        []string
	BeABParams         map[string]interface{}
	RetainFields       []string // Fields to retain in recall response
}
type RecallEngineParam struct {
	Count        int
	Priority     int
	RecallType   string
	RecallName   string
	ScorerClause string
	TriggerType  string // user or be or fixvalue or user_vector
	UserTriggers []TriggerConfig
	TriggerValue string //
	TriggerParam BeTriggerParam
	//RecallParamName   string
	UserVectorTrigger            UserVectorTriggerConfig
	UserTriggerDaoConf           UserTriggerDaoConfig               // online table for u2i
	UserTriggerRulesConf         UserTriggerRulesConfig             // be recall diversity trigger, trigger have diff recall count
	UserCollaborativeDaoConf     UserCollaborativeDaoConfig         // offline table for u2i
	UserRealtimeEmbeddingTrigger UserRealtimeEmbeddingTriggerConfig // get user feature and invoke eas model, get item embedding sink to be
	UserEmbeddingO2OTrigger      UserEmbeddingO2OTriggerConfig

	ItemIdName             string
	TriggerIdName          string
	RecallTableName        string
	DiversityParam         string
	CustomParams           map[string]interface{}
	TriggerLimit           int
	IVFNprobePct           float32
	Timeout                int          // per-way recall timeout in milliseconds, 0 means no per-way timeout
	VersionId              string       // item vector table version
	UserEmbeddingVersionId string       // user vector table version
	Item2XConf             Item2XConfig // aggregate item triggers to item property(x) triggers, empty XKey means disabled
}

// Item2XConfig aggregates item level trigger weights into item property(x) level triggers.
// XKey is the property field name, non-empty XKey enables the aggregation.
// When Item2XTable is empty, the property value comes from UserTriggerDaoConf.PropertyFields (mode 1);
// otherwise the property value is joined from Item2XTable by item id (mode 2).
type Item2XConfig struct {
	XKey             string // property field name, non-empty means enabled; must be in PropertyFields when Item2XTable is empty
	XDelimiter       string // delimiter to split multi-value property, empty means single value
	XCount           int    // max number of property triggers after aggregation, 0 means no limit
	AdapterType      string // hologres or featurestore, only used when Item2XTable is not empty
	HologresName     string // hologres datasource name
	FeatureStoreName string // featurestore datasource name
	Item2XTable      string // hologres table name or featurestore feature view name, empty means mode 1
	ItemKeyField     string // item id field name of Item2XTable, only for hologres, default is item_id
	CacheSize        int    // local cache size of itemId => property value, 0 means cache disabled
	CacheTime        int    // cache expire time in seconds, default is 3600
}
type RecallNameMappingConfig struct {
	Format string
	Fields []string
}
type BeRecallParam struct {
	Count        int
	Priority     int
	RecallType   string
	RecallName   string
	ScorerClause string
	TriggerType  string // user or be or fixvalue or user_vector
	UserTriggers []TriggerConfig
	TriggerValue string //
	TriggerParam BeTriggerParam
	//RecallParamName   string
	UserVectorTrigger            UserVectorTriggerConfig
	UserTriggerDaoConf           UserTriggerDaoConfig               // online table for u2i
	UserTriggerRulesConf         UserTriggerRulesConfig             // be recall diversity trigger, trigger have diff recall count
	UserCollaborativeDaoConf     UserCollaborativeDaoConfig         // offline table for u2i
	UserRealtimeEmbeddingTrigger UserRealtimeEmbeddingTriggerConfig // get user feature and invoke eas model, get item embedding sink to be
	UserEmbeddingO2OTrigger      UserEmbeddingO2OTriggerConfig

	ItemIdName      string
	TriggerIdName   string
	RecallTableName string
	DiversityParam  string
	CustomParams    map[string]interface{}
}
type UserTriggerRulesConfig struct {
	DefaultValue  int
	TriggerCounts []int
}
type UserVectorTriggerConfig struct {
	CacheTime        int
	CachePrefix      string
	RecallAlgo       string
	UserFeatureConfs []FeatureLoadConfig // get user features
}
type UserEmbeddingO2OTriggerConfig struct {
	BizName             string
	RecallName          string
	BeName              string
	SeqDelimiter        string              // seq feature delimiter
	MultiValueDelimiter string              // multi value feature delimiter
	UserFeatureConfs    []FeatureLoadConfig // get user features
}
type UserRealtimeEmbeddingTriggerConfig struct {
	DebugLogDatahub    string
	EmbeddingNum       int
	RecallAlgo         string
	DistinctParamName  string
	DistinctParamValue string
	UserFeatureConfs   []FeatureLoadConfig // get user features
	Debug              bool
	IgnoreModelVersion bool // ignore pass_through_data version/model_version from EAS response
}

type BeTriggerParam struct {
	BizName   string
	FieldName string
}
type ColdStartDaoConfig struct {
	SqlDaoConfig
	TimeInterval int // second
	// ItemCacheSize is the max number of items whose features are kept in memory
	// by ColdStartRecall on featurestore, default 500000. Only used when
	// FilterParams is set, it should cover the items passing ItemFilterParams.
	ItemCacheSize int
}
type SqlDaoConfig struct {
	DaoConfig
	Limit        int
	WhereClause  string
	PrimaryKey   string
	SelectFields string
	OrderBy      string
}
type RealTimeUser2ItemDaoConfig struct {
	UserTriggerDaoConf    UserTriggerDaoConfig
	Item2ItemTable        string
	SimilarItemIdField    string
	SimilarItemScoreField string

	Item2XTable string
	X2ItemTable string
	XKey        string
	XDelimiter  string

	// FeatureStore i2i feature view name
	Item2ItemFeatureViewName string
	MergeMode                string

	I2ICacheSize int
	I2ICacheTime int // seconds
}
type UserTriggerDaoConfig struct {
	SqlDaoConfig
	NoUsePlayTimeField bool
	ItemCount          int
	TriggerCount       int
	EventPlayTime      string
	EventWeight        string
	WeightExpression   string
	WeightMode         string
	PropertyFields     []string
	DiversityRules     []TriggerDiversityRuleConfig

	BeItemFeatureKeyName      string
	BeTimestampFeatureKeyName string
	BeEventFeatureKeyName     string
	BePlayTimeFeatureKeyName  string

	ItemIdFieldName    string
	TimestampFieldName string
	EventFieldName     string
	PlayTimeFieldName  string

	AdditionUid string

	TriggerTimeWindow int64 // only use behaviors within recent N seconds, 0 means no time window filter

	// 仅 featurestore 适配器生效，同一请求内共享取数参数相同的原始行为明细。
	ShareBehaviorInRequest bool
}
type TriggerDiversityRuleConfig struct {
	Dimensions []string
	Size       int
}
type HologresVectorConfig struct {
	HologresName         string
	VectorTable          string // example: "item_emb_{partition}", '{partition}' will be replaced by partition info
	VectorKeyField       string
	VectorEmbeddingField string
	WhereClause          string
	TimeInterval         int
}
type BeVectorConfig struct {
	BizName              string //
	VectorKeyField       string
	VectorEmbeddingField string
}
type MilvusVectorConfig struct {
	VectorKeyField       string
	VectorEmbeddingField string
	CollectionName       string
	MetricType           string
	SearchParams         map[string]interface{}
}
type UserCollaborativeDaoConfig struct {
	DaoConfig
	User2ItemTable           string
	Item2ItemTable           string
	User2ItemFeatureViewName string
	Item2ItemFeatureViewName string
	Item2XTable              string
	X2ItemTable              string
	XKey                     string
	XDelimiter               string

	Normalization string // set "on" to enable it, otherwise set "off", enabled by default
}
type ItemCollaborativeDaoConfig struct {
	DaoConfig
	Item2ItemTable string
}
type User2ItemDaoConfig struct {
	DaoConfig
	User2ItemTable string
	Item2ItemTable string
}
type UserTopicDaoConfig struct {
	DaoConfig
	UserTopicTable string
	TopicItemTable string
	IndexName      string
}

type VectorDaoConfig struct {
	DaoConfig
	EmbeddingField string
	KeyField       string

	// set the following fields to get partition info,
	// if not set, '{partition}' in table name won't be replaced (if it exists)
	PartitionInfoTable string
	PartitionInfoField string
}

type GraphConfig struct {
	Host     string
	UserName string
	Passwd   string
}

type RedisConfig struct {
	Host           string
	Port           int
	Password       string
	DbNum          int
	MaxIdle        int
	ConnectTimeout int
	ReadTimeout    int
	WriteTimeout   int
}
type MysqlConfig struct {
	DSN string
}
type ClickHouseConfig struct {
	DSN string
}
type HologresConfig struct {
	DSN string
}
type LindormConfig struct {
	Url      string
	User     string
	Password string
	Database string
}
type FeatureStoreConfig struct {
	AccessId  string
	AccessKey string
	RegionId  string
	Domain    string
	TestMode  bool

	ProjectName       string
	FeatureDBUsername string
	FeatureDBPassword string
	HologresPort      int
	HologresUsername  string
	HologresPassword  string
}

// FeatureCacheConfig defines the data source and policy of an on-demand cache.
// Scene DAOs reference its name and provide only lookup keys and destinations.
type FeatureCacheConfig struct {
	FeatureStoreName       string
	FeatureStore           string // user or item; immutable for a name across reloads.
	FeatureStoreViewName   string
	FeatureStoreModelName  string
	FeatureStoreEntityName string
	SelectFields           string // View projection; model fields come from its definition.
	FeatureStoreOptions    FeatureStoreOptionsConfig
	CacheSize              int
	CacheTime              int // Expiration after write in seconds; zero defaults to 3600.
}

type FeatureViewCacheConfig struct {
	FeatureStoreName       string // reference to FeatureStoreConfs key
	FeatureStoreViewName   string // FeatureView name in the FeatureStore project
	SelectFields           string // comma-separated fields to cache, "*" for all
	RefreshIntervalMinutes int    // full re-scan interval (default 60)
}
type KafkaConfig struct {
	BootstrapServers string
	Topic            string
}
type DatahubConfig struct {
	AccessId       string
	AccessKey      string
	Endpoint       string
	ProjectName    string
	TopicName      string
	CompressorType string
	Schemas        []DatahubTopicSchema
}
type BEConfig struct {
	Username    string
	Password    string
	Endpoint    string
	ReleaseType string // values: product or dev or prepub
}
type REConfig struct {
	Username      string
	Password      string
	Endpoint      string
	Authorization string
	InstanceId    string
}
type Ha3EngineConfig struct {
	Username   string
	Password   string
	Endpoint   string
	InstanceId string
	Timeout    int
}
type OpenSearchConfig struct {
	EndPoint        string
	AccessKeyId     string
	AccessKeySecret string
}
type DatahubTopicSchema struct {
	Field string

	//Type is the type of the datahub tuple field,valid value is string, integer
	Type string
}
type HBaseConfig struct {
	ZKQuorum string
}
type HBaseThriftConfig struct {
	Host     string
	User     string
	Password string
}
type TableStoreConfig struct {
	EndPoint        string
	InstanceName    string
	AccessKeyId     string
	AccessKeySecret string
	RoleArn         string
}
type SlsConfig struct {
	EndPoint        string
	AccessKeyId     string
	AccessKeySecret string
	ProjectName     string
	LogstoreName    string
}
type SceneConfig struct {
	Categories []string
}
type CategoryConfig struct {
	RecallNames            []string
	FallbackConfig         *FallbackConfig
	AIChatConfig           *AIChatConfig
	SuggestionConfig       *SuggestionConfig
	AutoInvokeCallBack     bool
	AutoInvokeCallBackRate int
	OutputFields           []string
	// DebugOutputFields is the dedicated output fields used only when the
	// request carries debug=true. When it is not empty in debug mode, it
	// completely replaces OutputFields; normal requests are not affected.
	DebugOutputFields []string
	SubRank           map[string]any
	LogResponseBody   bool
}

type AIChatConfig struct {
	DefaultLanguage             string
	OutputLanguages             []string
	PlannerPromptTemplates      map[string]string
	PlannerToolStrict           bool
	PlannerToolChoice           string
	ReplyPromptTemplates        map[string]string
	FallbackTemplates           map[string]map[string]string
	ToolMaxRounds               int
	DisplayItemCountMax         int
	LLMAlgoName                 string
	RecallName                  string
	KnowledgePlannerInstruction string
	SessionFeatureStoreName     string
	SessionFeatureView          string
	SessionMaxTurns             int
	SessionMaxTokens            int
	FineRankConfig              *AIShoppingFineRankConfig
}

type AIShoppingFineRankConfig struct {
	CandidateCount int
	RankConf       RankConfig
}

type SuggestionConfig struct {
	RecallName      string
	LLMAlgoName     string
	PromptTemplates map[string]string
	ToolDescription string
}

type FallbackConfig struct {
	Timeout int
	DaoConfig
	CacheTime           int
	CacheConfig         string
	CompleteItemsIfNeed bool
}

type RankConfig struct {
	RankAlgoList    []string
	RankScore       string
	Processor       string
	ContextFeatures []string
	ItemFeatures    []string
	BatchCount      int
	ScoreRewrite    map[string]string
	ASTType         string
}
type ActionConfig struct {
	ActionType string
	ActionName string
}
type OperatorValueConfig struct {
	Type string // "property", "function"
	Name string
	From string // item or user
}
type LogConfig struct {
	RetensionDays int
	DiskSize      int    // unit : G, if value = 20, the true size is 20G
	LogLevel      string // valid value is DEBUG, INFO , ERROR , FATAL
	Output        string // valid value is file, console
	SLSName       string
}
type ABTestConfig struct {
	Host  string
	Token string
}
type FilterConfig struct {
	Name                      string
	FilterType                string
	FilterTypeVersion         string
	DaoConf                   DaoConfig
	MaxItems                  int
	TimeInterval              int // second
	RetainNum                 int
	ClearLogIfNotEnoughScene  string
	Dimension                 string
	ScoreWeight               float64
	GroupMinNum               int
	GroupMaxNum               int
	GroupWeightStrategy       string
	GroupWeightDimensionLimit map[string]int
	WriteLogExcludeScenes     []string
	GenerateItemDataFuncName  string
	GenerateItemDataExpr      string
	GenerateUserDataExpr      string
	AdjustCountConfs          []AdjustCountConfig
	ItemStateDaoConf          ItemStateDaoConfig
	FilterEvaluableExpression string
	FilterParams              []FilterParamConfig
	DiversityDaoConf          DiversityDaoConfig
	DiversityMinCount         int
	FilterVal                 FilterValue
	ItemStateCacheSize        int
	ItemStateCacheTime        int
	Conditions                []FilterParamConfig
	SnakeType                 string

	// RRF (Reciprocal Rank Fusion) multi-recall fusion config, used in RRFusionFilter
	RRFConf RRFConfig

	// config used in DimensionFieldUniqueFilter to keep the best item within each duplicate group
	UniqueKeepConf UniqueKeepConfig

	ConditionFilterConfs struct {
		FilterConfs []struct {
			Conditions []FilterParamConfig
			FilterName string
		}
		DefaultFilterName string
	}

	Features []FeatureConfig // use in ItemStateFilter to transform item feature
	// for memory alignment
	ShuffleItem           bool
	WriteLog              bool
	OnlyLogUserExposeFlag bool
	EnsureDiversity       bool
}
type BeFilterConfig struct {
	FilterConfig
}
type UniqueKeepConfig struct {
	Property string // item property name used for comparison within duplicate group, e.g. "distance"
	Strategy string // "min" keeps the item with the smallest property value, "max" keeps the largest; empty keeps the first occurrence
}
type FilterValue struct {
	SelectCol   string
	WhereClause string
}
type SortConfig struct {
	Name                    string
	SortType                string
	SortByField             string
	SortOrder               string // "asc" 表示升序，"desc" 表示降序（默认）
	SwitchThreshold         float64
	DiversitySize           int
	ExploreItemSize         int
	Size                    int
	DPPConf                 DPPSortConfig
	SSDConf                 SSDSortConfig
	PIDConf                 PIDControllerConfig
	MixSortRules            []MixSortConfig
	BoostScoreConditions    []BoostScoreCondition
	DistinctIdConditions    []DistinctIdCondition
	Conditions              []FilterParamConfig
	ExcludeRecalls          []string
	DiversityRules          []DiversityRuleConfig
	ExclusionRules          []ExclusionRuleConfig
	TimeInterval            int
	BoostScoreByWeightDao   BoostScoreByWeightDaoConfig
	MultiValueDimensionConf []MultiValueDimensionConfig
	CrossPageDiversity      CrossPageDiversityConfig

	Debug                         bool
	RemainItem                    bool
	BoostScoreConditionsFilterAll bool
	ConditionSortConfs            struct {
		SortConfs []struct {
			Conditions []FilterParamConfig
			SortName   string
		}
		DefaultSortName string
	}
}

type MultiValueDimensionConfig struct {
	DimensionName string
	Delimiter     string
}
type BoostScoreByWeightDaoConfig struct {
	DaoConfig
	ItemFieldName   string
	WeightFieldName string
}

type MixSortConfig struct {
	MixStrategy   string // fix_position, random_position
	Positions     []int
	PositionField string
	Number        int
	NumberRate    float64
	RecallNames   []string
	Conditions    []FilterParamConfig
}
type DiversityRuleConfig struct {
	Dimensions    []string
	IntervalSize  int
	WindowSize    int
	FrequencySize int
	Weight        int
}
type ExclusionRuleConfig struct {
	Positions  []int
	Conditions []FilterParamConfig
}
type FilterParamConfig struct {
	Name     string
	Domain   string
	Operator string
	Type     string // string, int, int64
	Value    interface{}
	Configs  []FilterParamConfig
}
type BoostScoreCondition struct {
	Expression string
	Conditions []FilterParamConfig
}
type DistinctIdCondition struct {
	DistinctId     int
	Conditions     []FilterParamConfig
	DistinctIdName string
}
type ItemStateDaoConfig struct {
	DaoConfig
	ItemFieldName      string
	WhereClause        string
	SelectFields       string
	DefaultFieldValues map[string]any
}
type DiversityDaoConfig struct {
	DaoConfig
	ItemKeyField       string
	DistinctFields     []string
	CacheTimeInMinutes int
	CacheSize          int
}

// CrossPageDiversityConfig warms up the diversity window with the tail items
// of the previous page, so that diversity rules take effect across pages.
type CrossPageDiversityConfig struct {
	Enable           bool
	LastItemIdsParam string // request param name, default "last_page_item_ids"
	DiversityDaoConf DiversityDaoConfig
}
type AdjustCountConfig struct {
	RecallName string
	Count      int
	Type       string
	Expression string
	Weight     int
}

// RRFConfig defines the RRF fusion parameters.
type RRFConfig struct {
	K             float64
	DefaultWeight float64
	Rules         []RRFRule
}

// RRFRule defines a single recall path used by RRFusionFilter.
type RRFRule struct {
	RecallName string
	Weight     float64
}
type CallBackConfig struct {
	DataSource      DataSourceConfig
	RankConf        RankConfig
	RawFeatures     bool
	RawFeaturesRate int
	ItemSize        int
	ItemSizeRate    int
	UseUserFeatures bool
	// DebugLevel is the debug_level sent to the easyrec processor, it defaults
	// to 3 when not set. Set it to 6 to let the processor write the feature log
	// on its own side, in that case DataSource can be left empty.
	DebugLevel int
}
type EmbeddingConfig struct {
	DataSource DataSourceConfig
	RankConf   RankConfig
}
type GeneralRankConfig struct {
	FeatureLoadConfs []FeatureLoadConfig
	RankConf         RankConfig
	ActionConfs      []ActionConfig
}
type ColdStartGeneralRankConfig struct {
	GeneralRankConfig
	RecallNames []string
}
type ColdStartRankConfig struct {
	RecallName           string
	AlgoName             string
	OnlyEmbeddingFeature bool
}

type DataSourceConfig struct {
	Name string
	Type string
}

type TriggerConfig struct {
	TriggerKey   string
	DefaultValue string
	Boundaries   []int
}

type DPPSortConfig struct {
	Name               string
	DaoConf            DaoConfig
	TableName          string
	TableSuffixParam   string
	TablePKey          string
	EmbeddingColumn    string
	EmbeddingSeparator string
	// EmbeddingPrecision selects the cache numeric type: "float32" halves memory,
	// empty or "float64" (default) keeps full precision.
	EmbeddingPrecision string
	Alpha              float64
	CacheTimeInMinutes int
	CacheSize          int
	EmbeddingHookNames []string
	NormalizeEmb       string
	WindowSize         int
	AbortRunCount      int
	CandidateCount     int
	MinScorePercent    float64
	EmbMissedThreshold float64
	FilterRetrieveIds  []string
	EnsurePositiveSim  string
	// CrossPageEnable conditions the first DPP window on the tail items of the
	// previous page passed by the client, so diversification spans pages. Only
	// effective when an embedding table/view datasource is configured.
	CrossPageEnable bool
	// LastItemIdsParam is the request param carrying the previous page item ids,
	// default "last_page_item_ids" (same param as DiversityRuleSortV2).
	LastItemIdsParam string
}
type SSDSortConfig struct {
	Name               string
	DaoConf            DaoConfig
	TableName          string
	TableSuffixParam   string
	TablePKey          string
	EmbeddingColumn    string
	EmbeddingSeparator string
	// EmbeddingPrecision selects the cache numeric type: "float32" halves memory,
	// empty or "float64" (default) keeps full precision.
	EmbeddingPrecision string
	Gamma              float64
	UseSSDStar         bool
	// RemainItem 为 true 时，重排头部后按分数降序保留其余 item，供后续重排使用。
	RemainItem         bool
	CacheTimeInMinutes int
	CacheSize          int
	NormalizeEmb       string
	WindowSize         int
	AbortRunCount      int
	CandidateCount     int
	MinScorePercent    float64
	EmbMissedThreshold float64
	FilterRetrieveIds  []string
	EnsurePositiveSim  string
	Condition          *BoostScoreCondition
}
type DebugConfig struct {
	Rate       int
	DebugUsers []string
	// OutputType represent log write to console or datahub or file
	OutputType  string
	DatahubName string
	KafKaName   string
	FilePath    string
	MaxFileNum  int
}

type FeatureLogConfig struct {
	OutputType   string
	Rate         int
	DebugUsers   []string
	DatahubName  string
	KafKaName    string
	UserFeatures string
	ItemFeatures string

	// FeatureStoreName is required when OutputType=featurestore,
	// it is the name of FeatureStoreConfs
	FeatureStoreName string
	// FeatureStoreViewName is required when OutputType=featurestore,
	// feature logs are written to this feature view of FeatureDB via fs sdk direct write
	FeatureStoreViewName string
	// LogItems is only used when OutputType=featurestore,
	// when enabled, all item infos are merged into one record in the single feature log,
	// default is false which means item infos are not logged
	LogItems bool

	SplitUserItemLogs bool
}

type PipelineConfig struct {
	Name              string
	RecallNames       []string
	FilterNames       []string
	GeneralRankConf   GeneralRankConfig
	FeatureLoadConfs  []FeatureLoadConfig
	RankConf          RankConfig
	ColdStartRankConf ColdStartRankConfig
	SortNames         []string
}

func newRecommendConfig() *RecommendConfig {
	conf := RecommendConfig{
		RunMode: "daily",
		ListenConf: ListenConfig{
			HttpAddr: "",
			HttpPort: 8000,
		},
	}

	return &conf
}

func CopyConfig(src, dst *RecommendConfig, filters ...func(string) bool) {
	srcVal := reflect.ValueOf(src).Elem()
	srcType := reflect.TypeOf(src).Elem()
	dstVal := reflect.ValueOf(dst).Elem()

	numOfFields := srcVal.NumField()
	for i := 0; i < numOfFields; i++ {
		fieldType := srcType.Field(i)
		flag := true
		for _, filter := range filters {
			flag = filter(fieldType.Name)
			if !flag {
				break
			}
		}
		if !flag {
			continue
		}
		elemField := dstVal.FieldByName(fieldType.Name)
		if elemField.CanSet() {
			fieldVal := srcVal.Field(i)
			elemField.Set(fieldVal)
		}
	}
}

func loadConfigFromFile(filePath string) error {
	configer, err := config.NewConfig(adapterName, filePath)
	if err != nil {
		return err
	}
	rawdata := configer.RawData()

	err = json.Unmarshal(rawdata, Config)
	if err != nil {
		return err
	}

	return nil
}

// LoadConfig load config from file or pairec config server
// First check the environment CONFIG_NAME, if exist, load config data from pairec config server
func LoadConfig(filePath string) error {

	if filePath == "" {
		filePath = os.Getenv("CONFIG_PATH")
	}

	if filePath == "" {
		return errors.New("config file path empty")
	}

	return loadConfigFromFile(filePath)
}

var notifyCh = make([]chan *RecommendConfig, 0)

func Subscribe() <-chan *RecommendConfig {
	ch := make(chan *RecommendConfig)
	notifyCh = append(notifyCh, ch)
	return ch
}

func UpdateConf(conf *RecommendConfig) {
	Config = conf
	go func() {
		for _, ch := range notifyCh {
			ch <- conf
		}
	}()
}
