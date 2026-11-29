package migrations

import (
	"github.com/Fakaka/internal/constants"
	"github.com/Fakaka/internal/platform/database/gormdb"
	"gorm.io/gorm"

	affiliatedomain "github.com/Fakaka/internal/modules/affiliate/domain"
	apicredentialdomain "github.com/Fakaka/internal/modules/apicredential/domain"
	auditlogdomain "github.com/Fakaka/internal/modules/auditlog/domain"
	cardpooldomain "github.com/Fakaka/internal/modules/cardpool/domain"
	cardsecretdomain "github.com/Fakaka/internal/modules/cardsecret/domain"
	cartdomain "github.com/Fakaka/internal/modules/cart/domain"
	categorydomain "github.com/Fakaka/internal/modules/catalog/category/domain"
	mappingdomain "github.com/Fakaka/internal/modules/catalog/mapping/domain"
	productdomain "github.com/Fakaka/internal/modules/catalog/product/domain"
	channelclientdomain "github.com/Fakaka/internal/modules/channelclient/domain"
	contentdomain "github.com/Fakaka/internal/modules/content/domain"
	coupondomain "github.com/Fakaka/internal/modules/coupon/domain"
	downstreamcallbackdomain "github.com/Fakaka/internal/modules/downstreamcallback/domain"
	fulfillmentdomain "github.com/Fakaka/internal/modules/fulfillment/domain"
	giftcarddomain "github.com/Fakaka/internal/modules/giftcard/domain"
	admindomain "github.com/Fakaka/internal/modules/identity/admin/domain"
	adminapitokendomain "github.com/Fakaka/internal/modules/identity/adminapitoken/domain"
	emailverificationdomain "github.com/Fakaka/internal/modules/identity/emailverification/domain"
	externalidentitydomain "github.com/Fakaka/internal/modules/identity/externalidentity/domain"
	invitecodedomain "github.com/Fakaka/internal/modules/identity/invitecode/domain"
	userdomain "github.com/Fakaka/internal/modules/identity/user/domain"
	memberleveldomain "github.com/Fakaka/internal/modules/memberlevel/domain"
	notificationdomain "github.com/Fakaka/internal/modules/notification/domain"
	orderdomain "github.com/Fakaka/internal/modules/order/domain"
	orderriskcontract "github.com/Fakaka/internal/modules/orderrisk/contract"
	orderriskdomain "github.com/Fakaka/internal/modules/orderrisk/domain"
	paymentdomain "github.com/Fakaka/internal/modules/payment/domain"
	procurementdomain "github.com/Fakaka/internal/modules/procurement/domain"
	promotiondomain "github.com/Fakaka/internal/modules/promotion/domain"
	reconciliationdomain "github.com/Fakaka/internal/modules/reconciliation/domain"
	resellerstore "github.com/Fakaka/internal/modules/reseller/infrastructure/gormstore"
	settingsstore "github.com/Fakaka/internal/modules/settings/infrastructure/gormstore"
	siteconnectiondomain "github.com/Fakaka/internal/modules/siteconnection/domain"
	broadcastdomain "github.com/Fakaka/internal/modules/telegram/broadcast/domain"
	walletdomain "github.com/Fakaka/internal/modules/wallet/domain"
)

// AutoMigrate owns the application-wide schema registry and ordered data migrations.
func AutoMigrate() error {
	db := gormdb.DB
	if err := db.AutoMigrate(
		&admindomain.Admin{},
		&adminapitokendomain.Token{},
		&userdomain.User{},
		&externalidentitydomain.Identity{},
		&invitecodedomain.InviteCode{},
		&affiliatedomain.Profile{},
		&affiliatedomain.Click{},
		&affiliatedomain.Commission{},
		&affiliatedomain.WithdrawRequest{},
		&walletdomain.Account{},
		&walletdomain.Transaction{},
		&walletdomain.RechargeOrder{},
		&auditlogdomain.UserLoginLog{},
		&auditlogdomain.AuthzAuditLog{},
		&notificationdomain.NotificationLog{},
		&auditlogdomain.AdminLoginLog{},
		&emailverificationdomain.Code{},
		&orderdomain.Order{},
		&orderdomain.OrderItem{},
		&orderdomain.OrderRefundRecord{},
		&orderriskdomain.LockKey{},
		&cartdomain.Item{},
		&paymentdomain.PaymentChannel{},
		&paymentdomain.Payment{},
		&cardpooldomain.CardRecord{},
		&cardpooldomain.CardEventRecord{},
		&cardpooldomain.Proxy{},
		&cardpooldomain.ChargeCode{},
		&cardsecretdomain.Secret{},
		&cardsecretdomain.Batch{},
		&giftcarddomain.GiftCard{},
		&giftcarddomain.GiftCardBatch{},
		&fulfillmentdomain.Fulfillment{},
		&coupondomain.Coupon{},
		&coupondomain.CouponUsage{},
		&promotiondomain.Promotion{},
		&categorydomain.Category{},
		&productdomain.Product{},
		&productdomain.ProductSKU{},
		&contentdomain.Post{},
		&contentdomain.PostProduct{},
		&contentdomain.PostCategory{},
		&contentdomain.Banner{},
		&settingsstore.SettingRecord{},
		&apicredentialdomain.ApiCredential{},
		&siteconnectiondomain.Connection{},
		&mappingdomain.Mapping{},
		&mappingdomain.SKUMapping{},
		&procurementdomain.Order{},
		&downstreamcallbackdomain.OrderRef{},
		&reconciliationdomain.Job{},
		&reconciliationdomain.Item{},
		&channelclientdomain.Client{},
		&broadcastdomain.Broadcast{},
		&memberleveldomain.MemberLevel{},
		&memberleveldomain.MemberLevelPrice{},
		&memberleveldomain.UserProductPrice{},
		&contentdomain.Media{},
	); err != nil {
		return err
	}

	if err := ensureUserOAuthIdentityUserProviderUniqueIndex(); err != nil {
		return err
	}
	if err := backfillPendingOrderRiskIPs(db); err != nil {
		return err
	}
	if err := resellerstore.Migrate(db); err != nil {
		return err
	}
	if err := migrateCartSKUUniqueIndex(); err != nil {
		return err
	}
	if err := ensureProductSKUMigration(); err != nil {
		return err
	}
	if err := ensureManualStockRemainingMigration(); err != nil {
		return err
	}
	if err := ensureCategoryParentMigration(); err != nil {
		return err
	}
	if err := ensurePaymentProviderBepusdtRenameMigration(); err != nil {
		return err
	}
	if err := ensurePaymentChannelBepusdtConfigMigration(); err != nil {
		return err
	}
	if err := ensurePaymentFeePolicyMigration(); err != nil {
		return err
	}
	if err := ensureOrderRefundPaymentFeeMigration(); err != nil {
		return err
	}
	if err := ensureOrderItemOriginalPriceMigration(); err != nil {
		return err
	}
	if err := ensureProductAffiliateRateMigration(); err != nil {
		return err
	}
	if err := ensureProductSourceMigration(); err != nil {
		return err
	}
	if err := ensureCartForeignKeyConstraints(); err != nil {
		return err
	}
	if err := ensureProcurementOrderForeignKeyConstraint(); err != nil {
		return err
	}
	if db.Migrator().HasColumn(&productdomain.Product{}, "price_currency") {
		if err := db.Migrator().DropColumn(&productdomain.Product{}, "price_currency"); err != nil {
			return err
		}
	}
	return nil
}

// backfillPendingOrderRiskIPs 只迁移仍可能占用库存的在途订单，避免启动时扫描全部历史订单。
func backfillPendingOrderRiskIPs(db *gorm.DB) error {
	type orderIPRow struct {
		ID       uint
		ClientIP string
	}
	var rows []orderIPRow
	if err := db.Model(&orderdomain.Order{}).
		Select("id", "client_ip").
		Where("deleted_at IS NULL AND status = ? AND (risk_ip IS NULL OR risk_ip = '') AND client_ip <> ''", constants.OrderStatusPendingPayment).
		Find(&rows).Error; err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		for _, row := range rows {
			riskIP := orderriskcontract.NormalizeRiskIP(row.ClientIP)
			if riskIP == "" {
				continue
			}
			if err := tx.Model(&orderdomain.Order{}).
				Where("id = ? AND (risk_ip IS NULL OR risk_ip = '')", row.ID).
				UpdateColumn("risk_ip", riskIP).Error; err != nil {
				return err
			}
		}
		return nil
	})
}
