// Package noti is the common part of the channels that send notifications:
// noti/mail, noti/telegram, noti/discord and noti/firebase. Each channel is a
// module with named clients, read from the config section noti.<channel>:
//
//	noti:
//	  telegram:
//	    ops:
//	      token: ${env:TELEGRAM_TOKEN}
//	      chat_id: "-1001234567890"
//
// A service registers the channels it uses, then gets a client by name
// anywhere once the app has started:
//
//	_ = a.RegisterOptional(telegram.Module())
//	...
//	bot, err := telegram.GetClient("ops")
//	if err != nil {
//		return fmt.Errorf("get telegram client: %w", err)
//	}
//	err = bot.Send(ctx, telegram.Message{Text: "deploy finished"})
//
// Send talks to the provider before it returns, and does not retry. In a
// request, hand it to a worker or a message consumer, and retry there unless the
// error is ErrRejected.
//
// The channels share no Message type: each one keeps what its provider offers.
package noti

import "errors"

var (
	// ErrRejected marks an error that sending the same message again cannot
	// fix, such as a wrong address, token or chat.
	ErrRejected = errors.New("rejected")
	// ErrClientNotFound means no client of that name is configured.
	ErrClientNotFound = errors.New("client not found")
	// ErrClientNotReady means the module of the channel is not registered, has
	// not finished Init, or has stopped.
	ErrClientNotReady = errors.New("client not ready")
)
