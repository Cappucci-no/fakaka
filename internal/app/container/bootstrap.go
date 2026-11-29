package container

import (
	"errors"

	"github.com/Fakaka/internal/cache"
	"github.com/Fakaka/internal/config"
	"github.com/Fakaka/internal/constants"
	"github.com/Fakaka/internal/logger"
	cardpoolgormstore "github.com/Fakaka/internal/modules/cardpool/infrastructure/gormstore"
	alipayadapter "github.com/Fakaka/internal/modules/payment/infrastructure/gateway/adapters/alipay"
	bepusdtadapter "github.com/Fakaka/internal/modules/payment/infrastructure/gateway/adapters/bepusdt"
	dujiaopayadapter "github.com/Fakaka/internal/modules/payment/infrastructure/gateway/adapters/dujiaopay"
	epayadapter "github.com/Fakaka/internal/modules/payment/infrastructure/gateway/adapters/epay"
	epusdtadapter "github.com/Fakaka/internal/modules/payment/infrastructure/gateway/adapters/epusdt"
	okpayadapter "github.com/Fakaka/internal/modules/payment/infrastructure/gateway/adapters/okpay"
	paypaladapter "github.com/Fakaka/internal/modules/payment/infrastructure/gateway/adapters/paypal"
	stripeadapter "github.com/Fakaka/internal/modules/payment/infrastructure/gateway/adapters/stripe"
	tokenpayadapter "github.com/Fakaka/internal/modules/payment/infrastructure/gateway/adapters/tokenpay"
	wechatpayadapter "github.com/Fakaka/internal/modules/payment/infrastructure/gateway/adapters/wechatpay"
	paymentprovider "github.com/Fakaka/internal/modules/payment/infrastructure/gateway/provider"
	"github.com/Fakaka/internal/paylink"
	"github.com/Fakaka/internal/platform/database/gormdb"
	"github.com/Fakaka/internal/queue"
)

// migrateLegacyCardPool 把旧的 cards.json 卡库一次性搬进库表（幂等，文件不存在或
// 库里已有卡时什么都不做）。
func migrateLegacyCardPool() error {
	imported, err := cardpoolgormstore.MigrateCardFile(
		gormdb.DB,
		paylink.DefaultCardStorePath(),
		cardpoolgormstore.CardCipherProvider(),
	)
	if err != nil {
		return err
	}
	if imported > 0 {
		logger.Infow("card_pool_legacy_migrated", "cards", imported)
	}
	return nil
}

// NewContainer 初始化应用依赖容器。
func NewContainer(cfg *config.Config) (*Container, error) {
	if cfg == nil {
		return nil, errors.New("container config is nil")
	}
	if err := cache.InitRedis(&cfg.Redis); err != nil {
		logger.Warnw("provider_init_redis_failed", "error", err)
	}

	var queueClient *queue.Client
	if cfg.Queue.Enabled {
		qc, err := queue.NewClient(&cfg.Queue)
		if err != nil {
			logger.Errorw("provider_init_queue_client_failed", "error", err)
		} else {
			queueClient = qc
		}
	}

	c := &Container{
		Config:                  cfg,
		QueueClient:             queueClient,
		PaymentProviderRegistry: newPaymentProviderRegistry(),
	}
	if err := c.initRepositories(); err != nil {
		return nil, err
	}
	c.initServices()
	if err := migrateLegacyCardPool(); err != nil {
		// 卡池迁移失败不该阻断启动：后台卡库接口会返回「不可用」，人工补密钥后重启即可。
		logger.Warnw("card_pool_legacy_migration_failed", "error", err)
	}
	return c, nil
}

// newPaymentProviderRegistry 注册应用支持的全部支付适配器。
// PaymentService 构造时依赖完整注册表，因此该步骤必须先于 Service 装配。
func newPaymentProviderRegistry() *paymentprovider.Registry {
	registry := paymentprovider.NewRegistry()
	registry.Register(constants.PaymentProviderOfficial, constants.PaymentChannelTypeStripe, stripeadapter.NewStripeAdapter())
	registry.Register(constants.PaymentProviderOfficial, constants.PaymentChannelTypePaypal, paypaladapter.NewPaypalAdapter())
	registry.Register(constants.PaymentProviderOfficial, constants.PaymentChannelTypeWechat, wechatpayadapter.NewWechatpayAdapter())
	registry.Register(constants.PaymentProviderOfficial, constants.PaymentChannelTypeAlipay, alipayadapter.NewAlipayAdapter())
	registry.Register(constants.PaymentProviderEpay, "", epayadapter.NewEpayAdapter())
	registry.Register(constants.PaymentProviderEpusdt, "", epusdtadapter.NewEpusdtAdapter())
	registry.Register(constants.PaymentProviderBepusdt, "", bepusdtadapter.NewBepusdtAdapter())
	registry.Register(constants.PaymentProviderDujiaoPay, "", dujiaopayadapter.NewDujiaoPayAdapter())
	registry.Register(constants.PaymentProviderTokenpay, "", tokenpayadapter.NewTokenpayAdapter())
	registry.Register(constants.PaymentProviderOkpay, "", okpayadapter.NewOkpayAdapter())
	return registry
}
