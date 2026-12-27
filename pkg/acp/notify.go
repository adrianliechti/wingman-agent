package acp

import (
	"context"
	"reflect"
)

// Notify sends one session update, wrapping the notification envelope every
// bridge would otherwise spell out at each call site.
func Notify(ctx context.Context, conn ClientConnection, sid SessionId, update SessionUpdate) error {
	ctx, cancel := context.WithTimeout(ctx, WriteTimeout)
	defer cancel()
	_, err := Call(ctx, func() (struct{}, error) {
		return struct{}{}, conn.SessionUpdate(ctx, SessionNotification{SessionId: sid, Update: update})
	})
	return err
}

func UpdateAvailableCommands(commands []AvailableCommand) SessionUpdate {
	return SessionUpdate{AvailableCommandsUpdate: &AvailableCommandsUpdate{AvailableCommands: commands}}
}

// Configuration updates replace the complete list, including options removed
// by a model change. Publish before returning a successful setter response.
func NotifyConfig(ctx context.Context, conn ClientConnection, sid SessionId, before, after []SessionConfigOption) error {
	if conn == nil || ctx.Value(initialConfigKey{}) != nil || reflect.DeepEqual(before, after) {
		return nil
	}
	return Notify(ctx, conn, sid, SessionUpdate{ConfigOptionUpdate: &ConfigOptionUpdate{ConfigOptions: after}})
}
