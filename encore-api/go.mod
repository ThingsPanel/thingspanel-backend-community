module encore.app

go 1.24.0

require (
	encore.dev v1.57.13
	github.com/alicebob/miniredis/v2 v2.36.1
	github.com/beorn7/perks v1.0.1 // indirect
	github.com/casbin/casbin/v2 v2.135.0
	github.com/coreos/go-oidc/v3 v3.14.1
	github.com/eclipse/paho.mqtt.golang v1.5.0
	github.com/go-sql-driver/mysql v1.7.0
	github.com/golang-jwt/jwt/v5 v5.2.2
	github.com/google/uuid v1.6.0
	github.com/jackc/pgx/v5 v5.7.6
	github.com/klauspost/compress v1.17.9 // indirect
	github.com/munnerz/goautoneg v0.0.0-20191010083416-a7dc8b61c822 // indirect
	github.com/prometheus/client_golang v1.20.5
	github.com/prometheus/client_model v0.6.1 // indirect
	github.com/prometheus/common v0.61.0 // indirect
	github.com/prometheus/procfs v0.15.1 // indirect
	github.com/redis/go-redis/v9 v9.7.0
	github.com/santhosh-tekuri/jsonschema/v6 v6.0.2
	github.com/shirou/gopsutil v3.21.11+incompatible
	github.com/stretchr/testify v1.11.1
	github.com/swaggo/files v1.0.1
	github.com/yuin/gopher-lua v1.1.1
	golang.org/x/crypto v0.42.0
	golang.org/x/net v0.43.0
	golang.org/x/oauth2 v0.28.0
	google.golang.org/protobuf v1.35.2 // indirect
	gopkg.in/yaml.v3 v3.0.1
)

require (
	github.com/alicebob/gopher-json v0.0.0-20230218143504-906a9b012302 // indirect
	github.com/bmatcuk/doublestar/v4 v4.6.1 // indirect
	github.com/casbin/govaluate v1.3.0 // indirect
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/davecgh/go-spew v1.1.2-0.20180830191138-d8f796af33cc // indirect
	github.com/dgryski/go-rendezvous v0.0.0-20200823014737-9f7001d12a5f // indirect
	github.com/go-jose/go-jose/v4 v4.0.5 // indirect
	github.com/go-ole/go-ole v1.2.6 // indirect
	github.com/gorilla/websocket v1.5.3 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.2 // indirect
	github.com/jinzhu/inflection v1.0.0 // indirect
	github.com/jinzhu/now v1.1.5 // indirect
	github.com/kr/text v0.2.0 // indirect
	github.com/layeh/gopher-json v0.0.0-20201124131017-552bb3c4c3bf // indirect
	github.com/pmezard/go-difflib v1.0.1-0.20181226105442-5d4384ee4fb2 // indirect
	github.com/rogpeppe/go-internal v1.14.1 // indirect
	github.com/sirupsen/logrus v1.9.3 // indirect
	github.com/tklauser/go-sysconf v0.3.14 // indirect
	github.com/tklauser/numcpus v0.8.0 // indirect
	github.com/yusufpapurcu/wmi v1.2.4 // indirect
	golang.org/x/sync v0.17.0 // indirect
	golang.org/x/sys v0.36.0 // indirect
	golang.org/x/text v0.29.0 // indirect
	gorm.io/datatypes v1.2.0 // indirect
)

require (
	github.com/ThingsPanel/thingspanel-backend-community/pkg/relational v0.0.0
	github.com/ThingsPanel/thingspanel-common-components/pkg/alarmnotification v0.0.0-20261231075229-121b6fe3f2fd
	github.com/ThingsPanel/thingspanel-common-components/pkg/devicecommand v0.0.0-20261231075229-121b6fe3f2fd
	github.com/ThingsPanel/thingspanel-common-components/pkg/devicegroup v0.0.0-20261231075229-121b6fe3f2fd
	github.com/ThingsPanel/thingspanel-common-components/pkg/devicemanagement v0.0.0-20261231075229-121b6fe3f2fd
	github.com/ThingsPanel/thingspanel-common-components/pkg/deviceruntime v0.0.0-20261231075229-121b6fe3f2fd
	github.com/ThingsPanel/thingspanel-common-components/pkg/platformaccess v0.0.0-20261231075229-121b6fe3f2fd
	github.com/ThingsPanel/thingspanel-common-components/pkg/resourceintegration v0.0.0-20261231075229-121b6fe3f2fd
	github.com/ThingsPanel/thingspanel-common-components/pkg/sceneautomation v0.0.0-20261231075229-121b6fe3f2fd
	gorm.io/driver/mysql v1.5.2
	gorm.io/driver/postgres v1.5.6
	gorm.io/gorm v1.25.7
	project v0.0.0
)

replace github.com/ThingsPanel/thingspanel-backend-community/pkg/relational => ../pkg/relational

replace project => ..
