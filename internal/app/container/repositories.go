package container

import (
	"fmt"

	affiliategormstore "github.com/Fakaka/internal/modules/affiliate/infrastructure/gormstore"
	apicredentialgormstore "github.com/Fakaka/internal/modules/apicredential/infrastructure/gormstore"
	auditloggormstore "github.com/Fakaka/internal/modules/auditlog/infrastructure/gormstore"
	cardpoolgormstore "github.com/Fakaka/internal/modules/cardpool/infrastructure/gormstore"
	cardsecretgormstore "github.com/Fakaka/internal/modules/cardsecret/infrastructure/gormstore"
	cartgormstore "github.com/Fakaka/internal/modules/cart/infrastructure/gormstore"
	categorygormstore "github.com/Fakaka/internal/modules/catalog/category/infrastructure/gormstore"
	mappinggormstore "github.com/Fakaka/internal/modules/catalog/mapping/infrastructure/gormstore"
	productgormstore "github.com/Fakaka/internal/modules/catalog/product/store/gormstore"
	channelclientstore "github.com/Fakaka/internal/modules/channelclient/infrastructure/gormstore"
	coupongormstore "github.com/Fakaka/internal/modules/coupon/infrastructure/gormstore"
	dashboardgormstore "github.com/Fakaka/internal/modules/dashboard/infrastructure/gormstore"
	downstreamcallbackgormstore "github.com/Fakaka/internal/modules/downstreamcallback/infrastructure/gormstore"
	fulfillmentgormstore "github.com/Fakaka/internal/modules/fulfillment/infrastructure/gormstore"
	giftcardgormstore "github.com/Fakaka/internal/modules/giftcard/infrastructure/gormstore"
	adminstore "github.com/Fakaka/internal/modules/identity/admin/infrastructure/gormstore"
	adminapitokenstore "github.com/Fakaka/internal/modules/identity/adminapitoken/infrastructure/gormstore"
	emailverificationstore "github.com/Fakaka/internal/modules/identity/emailverification/infrastructure/gormstore"
	externalidentitystore "github.com/Fakaka/internal/modules/identity/externalidentity/infrastructure/gormstore"
	userstore "github.com/Fakaka/internal/modules/identity/user/infrastructure/gormstore"
	memberlevelgormstore "github.com/Fakaka/internal/modules/memberlevel/infrastructure/gormstore"
	notificationgormstore "github.com/Fakaka/internal/modules/notification/infrastructure/gormstore"
	ordergormstore "github.com/Fakaka/internal/modules/order/infrastructure/gormstore"
	paymentgormstore "github.com/Fakaka/internal/modules/payment/infrastructure/gormstore"
	procurementgormstore "github.com/Fakaka/internal/modules/procurement/infrastructure/gormstore"
	promotiongormstore "github.com/Fakaka/internal/modules/promotion/infrastructure/gormstore"
	reconciliationgormstore "github.com/Fakaka/internal/modules/reconciliation/infrastructure/gormstore"
	resellergormstore "github.com/Fakaka/internal/modules/reseller/infrastructure/gormstore"
	settingsstore "github.com/Fakaka/internal/modules/settings/infrastructure/gormstore"
	siteconnectiongormstore "github.com/Fakaka/internal/modules/siteconnection/infrastructure/gormstore"
	broadcaststore "github.com/Fakaka/internal/modules/telegram/broadcast/infrastructure/gormstore"
	walletgormstore "github.com/Fakaka/internal/modules/wallet/infrastructure/gormstore"
	"github.com/Fakaka/internal/platform/database/gormdb"
)

func (c *Container) initRepositories() error {
	db := gormdb.DB
	c.AdminStore = adminstore.New(db)
	c.AdminAPITokenStore = adminapitokenstore.New(db)
	c.UserStore = userstore.New(db)
	c.ExternalIdentityStore = externalidentitystore.New(db)
	c.EmailVerificationStore = emailverificationstore.New(db)
	orderStore := ordergormstore.New(db, c.Config.App.SecretKey)
	if _, err := orderStore.BackfillGuestCredentialHashes(); err != nil {
		return fmt.Errorf("backfill guest order credentials: %w", err)
	}
	c.OrderStore = orderStore
	c.PaymentStore = paymentgormstore.New(db, c.Config.App.SecretKey)
	c.PaymentChannelStore = paymentgormstore.NewChannelStore(db)
	c.CardSecretRepo = cardsecretgormstore.New(db)
	c.CardSecretBatchRepo = cardsecretgormstore.NewBatch(db)
	c.ChargeCodeRepo = cardpoolgormstore.NewChargeCodeStore(db)
	c.CardPoolProxyRepo = cardpoolgormstore.NewProxyStore(db, cardpoolgormstore.CardCipherProvider())
	c.GiftCardRepo = giftcardgormstore.New(db)
	c.FulfillmentStore = fulfillmentgormstore.New(db)
	c.ProductRepo = productgormstore.NewProductStore(db)
	c.ProductSKURepo = productgormstore.NewSKUStore(db)
	c.CartRepo = cartgormstore.New(db)
	c.CouponRepo = coupongormstore.New(db)
	c.CouponUsageRepo = coupongormstore.NewUsageStore(db)
	c.PromotionRepo = promotiongormstore.New(db)
	c.WalletRepo = walletgormstore.New(db)
	c.CategoryRepo = categorygormstore.NewCategoryStore(db)
	c.SettingRepo = settingsstore.New(db)
	c.UserLoginLogRepo = auditloggormstore.NewUserLoginStore(db)
	c.AuthzAuditLogRepo = auditloggormstore.NewAuthzStore(db)
	c.NotificationLogRepo = notificationgormstore.NewLogStore(db)
	c.AdminLoginLogRepo = auditloggormstore.NewAdminLoginStore(db)
	c.DashboardRepo = dashboardgormstore.New(db)
	c.AffiliateRepo = affiliategormstore.New(db)
	c.ResellerStore = resellergormstore.New(db)
	c.ApiCredentialRepo = apicredentialgormstore.New(db)
	c.SiteConnectionRepo = siteconnectiongormstore.New(db)
	c.ProductMappingRepo = mappinggormstore.NewMappingStore(db)
	c.SKUMappingRepo = mappinggormstore.NewSKUMappingStore(db)
	c.ProcurementOrderRepo = procurementgormstore.New(db)
	c.DownstreamOrderRefRepo = downstreamcallbackgormstore.New(db)
	c.ReconciliationJobRepo = reconciliationgormstore.NewJobStore(db)
	c.ReconciliationItemRepo = reconciliationgormstore.NewItemStore(db)
	c.ChannelClientStore = channelclientstore.New(db)
	c.TelegramBroadcastRepo = broadcaststore.New(db)
	c.MemberLevelRepo = memberlevelgormstore.NewLevelStore(db)
	c.MemberLevelPriceRepo = memberlevelgormstore.NewPriceStore(db)
	c.UserProductPriceRepo = memberlevelgormstore.NewUserPriceStore(db)
	c.MemberLevelUserRepo = memberlevelgormstore.NewUserStore(db)
	return nil
}
