package container

import (
	"context"
	"fmt"

	"github.com/Fakaka/internal/logger"
	"github.com/Fakaka/internal/modules/content/infrastructure/gormstore"
	"github.com/Fakaka/internal/platform/database/gormdb"
	"github.com/Fakaka/internal/queue"

	cardpoolapp "github.com/Fakaka/internal/modules/cardpool/application"
	cardpoolcontract "github.com/Fakaka/internal/modules/cardpool/contract"
	cardpoolgormstore "github.com/Fakaka/internal/modules/cardpool/infrastructure/gormstore"
	cardsecretapp "github.com/Fakaka/internal/modules/cardsecret/application"
	cartapp "github.com/Fakaka/internal/modules/cart/application"
	categoryapp "github.com/Fakaka/internal/modules/catalog/category/application"
	contentapp "github.com/Fakaka/internal/modules/content/application"
	couponapp "github.com/Fakaka/internal/modules/coupon/application"
	couponproductadapter "github.com/Fakaka/internal/modules/coupon/infrastructure/productadapter"
	fulfillmentapp "github.com/Fakaka/internal/modules/fulfillment/application"
	fulfillmentqueue "github.com/Fakaka/internal/modules/fulfillment/infrastructure/queueadapter"
	giftcardapp "github.com/Fakaka/internal/modules/giftcard/application"
	giftcardsettingscurrency "github.com/Fakaka/internal/modules/giftcard/infrastructure/settingscurrency"
	memberlevelapp "github.com/Fakaka/internal/modules/memberlevel/application"
	orderapp "github.com/Fakaka/internal/modules/order/application"
	orderrefund "github.com/Fakaka/internal/modules/order/application/refund"
	ordercontract "github.com/Fakaka/internal/modules/order/contract"
	orderqueue "github.com/Fakaka/internal/modules/order/infrastructure/queueadapter"
	orderriskapp "github.com/Fakaka/internal/modules/orderrisk/application"
	orderrisklimiter "github.com/Fakaka/internal/modules/orderrisk/infrastructure/redislimiter"
	promotionapp "github.com/Fakaka/internal/modules/promotion/application"
	sitemapapp "github.com/Fakaka/internal/modules/sitemap/application"
	sitemapcontract "github.com/Fakaka/internal/modules/sitemap/contract"
	sitemapcache "github.com/Fakaka/internal/modules/sitemap/infrastructure/cacheadapter"
	sitemapcatalog "github.com/Fakaka/internal/modules/sitemap/infrastructure/catalogreader"
	walletapp "github.com/Fakaka/internal/modules/wallet/application"
	giftcardredeemgormuow "github.com/Fakaka/internal/workflows/giftcardredeem/infrastructure/gormuow"
)

// walletRefundEmailQueue 将钱包退款邮件端口适配到异步任务队列。
type walletRefundEmailQueue struct {
	client *queue.Client
}

// EnqueueRechargeRefundEmail 为本次退款建立独立的通知任务。
func (q walletRefundEmailQueue) EnqueueRechargeRefundEmail(rechargeID, refundID uint, status string) error {
	return q.client.EnqueueWalletRechargeRefundEmail(queue.WalletRechargeRefundEmailPayload{RechargeID: rechargeID, RefundID: refundID, Status: status})
}

// initApplicationServices 装配内容、购物车、订单、履约和营销用例。
func (c *Container) initApplicationServices() {
	postStore := gormstore.NewPostStore(gormdb.DB)
	postCategoryStore := gormstore.NewPostCategoryStore(gormdb.DB)
	c.ContentPostService = contentapp.NewPostService(
		postStore,
		postStore,
		postCategoryStore,
		contentapp.SystemClock{},
	)
	c.ContentPostCategoryService = contentapp.NewPostCategoryService(postCategoryStore)
	c.CategoryService = categoryapp.NewService(c.CategoryRepo)
	sitemapService, err := sitemapapp.NewService(
		sitemapcatalog.New(c.ProductRepo, c.CategoryRepo),
		sitemapcontract.PublishedPostReaderFunc(func(ctx context.Context, limit int) ([]sitemapcontract.PublishedPost, error) {
			posts, _, listErr := c.ContentPostService.ListPublic(ctx, contentapp.PublicPostQuery{
				Page:     1,
				PageSize: limit,
			})
			if listErr != nil {
				return nil, listErr
			}
			result := make([]sitemapcontract.PublishedPost, 0, len(posts))
			for _, post := range posts {
				result = append(result, sitemapcontract.PublishedPost{
					Slug:        post.Slug,
					CreatedAt:   post.CreatedAt,
					PublishedAt: post.PublishedAt,
				})
			}
			return result, nil
		}),
		sitemapcache.New(),
	)
	if err != nil {
		logger.Errorw("provider_init_sitemap_failed", "error", err)
		panic(err)
	}
	c.SitemapService = sitemapService
	c.CartService = cartapp.NewService(c.CartRepo, c.ProductRepo, c.ProductSKURepo, c.PromotionRepo, c.SettingService)
	c.WalletService = walletapp.NewService(walletapp.Options{
		Repository: c.WalletRepo, Transactions: c.WalletRepo, RefundConfig: c.SettingService,
		RefundEmails: walletRefundEmailQueue{client: c.QueueClient},
	})
	c.OrderRefundService = orderrefund.New(
		c.OrderStore,
		c.UserStore,
		c.AffiliateService,
		c.SettingService,
		c.WalletService,
		c.PaymentStore,
	)
	c.MemberLevelService = memberlevelapp.NewService(c.MemberLevelRepo, c.MemberLevelPriceRepo, c.MemberLevelUserRepo, c.UserProductPriceRepo)
	c.OrderRiskControlService = orderriskapp.NewService(orderriskapp.Options{
		Settings:    c.SettingService,
		RateLimiter: orderrisklimiter.New(),
	})
	orderQueue := orderqueue.New(c.QueueClient)
	c.OrderService = orderapp.NewOrderService(orderapp.OrderServiceOptions{
		OrderStore:              c.OrderStore,
		UserStore:               c.UserStore,
		ProductStore:            c.ProductRepo,
		ProductSKUStore:         c.ProductSKURepo,
		CouponStore:             c.CouponRepo,
		CouponUsageStore:        c.CouponUsageRepo,
		PromotionRepo:           c.PromotionRepo,
		Queue:                   orderQueue,
		SettingService:          c.SettingService,
		DefaultEmailConfig:      c.Config.Email,
		WalletService:           c.WalletService,
		AffiliateService:        c.AffiliateService,
		MemberLevelService:      c.MemberLevelService,
		ResellerPricingResolver: c.ResellerPricingResolver,
		ResellerAccounting:      c.ResellerAccountingLedger,
		RiskControlService:      c.OrderRiskControlService,
		ExpireMinutes:           c.Config.Order.PaymentExpireMinutes,
	})
	cardPoolStore := cardpoolgormstore.NewCardStore(gormdb.DB, cardpoolgormstore.CardCipherProvider())
	c.CardPoolService = cardpoolapp.NewRepositoryService(cardPoolStore)
	c.CardPoolProxyPool = cardpoolapp.NewProxyPool(c.CardPoolProxyRepo)
	c.CardPoolService.SetProxyPool(c.CardPoolProxyPool)
	c.ChargeCodeService = cardpoolapp.NewChargeCodeService(
		c.ChargeCodeRepo,
		c.CardPoolService,
		cardpoolgormstore.CardCipherProvider(),
	)
	c.ChargeCodeService.SetOrderStatusReader(orderStatusAdapter{store: c.OrderStore})

	c.FulfillmentService = fulfillmentapp.New(fulfillmentapp.Options{
		OrderStore:            c.OrderStore,
		FulfillmentStore:      c.FulfillmentStore,
		OrderQueue:            orderQueue,
		BotNotifier:           fulfillmentqueue.NewBotNotifier(c.QueueClient),
		SettingService:        c.SettingService,
		DefaultEmailConfig:    c.Config.Email,
		ExternalIdentityStore: c.ExternalIdentityStore,
		ChargeCodes:           c.ChargeCodeService,
	})
	c.CardSecretService = cardsecretapp.NewService(cardsecretapp.ServiceOptions{
		Secrets:      c.CardSecretRepo,
		Batches:      c.CardSecretBatchRepo,
		Transactions: c.CardSecretRepo,
		Products:     c.ProductRepo,
		ProductSKUs:  c.ProductSKURepo,
	})
	c.GiftCardService = giftcardapp.NewService(giftcardapp.Options{
		Repo:     c.GiftCardRepo,
		Users:    c.UserStore,
		Currency: giftcardsettingscurrency.New(c.SettingService),
		Redeemer: giftcardredeemgormuow.New(c.GiftCardRepo, c.WalletService),
	})
	c.CouponAdminService = couponapp.NewAdminService(c.CouponRepo).WithSKUDirectory(couponproductadapter.New(c.ProductSKURepo))
	c.PromotionAdminService = promotionapp.NewAdminService(c.PromotionRepo)
	c.ContentBannerService = contentapp.NewBannerService(
		gormstore.NewBannerStore(gormdb.DB),
		contentapp.SystemClock{},
	)
}

// 卡池端口与库实现之间的编译期契约：任何一方改签名都会在这里报错。
var _ cardpoolapp.CardRepository = (*cardpoolgormstore.CardStore)(nil)

// 兑换码对履约模块暴露的窄接口契约。
var _ cardpoolcontract.ChargeCodeIssuer = (*cardpoolapp.ChargeCodeService)(nil)

// var _ cardpoolcontract.ChargeCodeIssuer = (*cardpoolapp.ChargeCodeService)(nil) 的断言放在
// 兑换码服务装配处（见 initServices），这里只做订单状态的读取适配。
type orderStatusAdapter struct {
	store ordercontract.Store
}

func (a orderStatusAdapter) OrderStatus(orderID uint) (string, error) {
	order, err := a.store.GetByID(orderID)
	if err != nil {
		return "", err
	}
	if order == nil {
		return "", fmt.Errorf("order %d not found", orderID)
	}
	return order.Status, nil
}
