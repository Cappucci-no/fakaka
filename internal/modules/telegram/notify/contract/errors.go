package contract

import notificationcontract "github.com/Fakaka/internal/modules/notification/contract"

var (
	ErrNotifyConfigInvalid = notificationcontract.ErrConfigInvalid
	ErrNotifySendFailed    = notificationcontract.ErrSendFailed
)
