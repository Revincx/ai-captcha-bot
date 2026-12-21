package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// AdminConnection records the target chat (channel or group) that an administrator
// has connected to from a private DM session with the bot.
type AdminConnection struct {
	UserID      int64
	ChatID      int64
	ChatType    string
	ChatTitle   string
	ConnectedAt time.Time
}

// ConnectionRepo manages persistent private-DM admin connections.
type ConnectionRepo struct {
	db *sql.DB
}

// Get returns the active DM connection for userID, or found=false if none exists.
func (r *ConnectionRepo) Get(ctx context.Context, userID int64) (AdminConnection, bool, error) {
	var conn AdminConnection
	var connectedUnix int64
	err := r.db.QueryRowContext(
		ctx,
		`SELECT user_id, chat_id, chat_type, chat_title, connected_at
		 FROM admin_connections WHERE user_id = ?`,
		userID,
	).Scan(&conn.UserID, &conn.ChatID, &conn.ChatType, &conn.ChatTitle, &connectedUnix)
	if errors.Is(err, sql.ErrNoRows) {
		return AdminConnection{}, false, nil
	}
	if err != nil {
		return AdminConnection{}, false, fmt.Errorf("query admin_connections %d: %w", userID, err)
	}
	if connectedUnix > 0 {
		conn.ConnectedAt = time.Unix(connectedUnix, 0).UTC()
	}
	return conn, true, nil
}

// Set upserts the active DM connection for conn.UserID.
func (r *ConnectionRepo) Set(ctx context.Context, conn AdminConnection) error {
	if conn.ConnectedAt.IsZero() {
		conn.ConnectedAt = time.Now().UTC()
	}
	_, err := r.db.ExecContext(
		ctx,
		`INSERT INTO admin_connections (user_id, chat_id, chat_type, chat_title, connected_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(user_id) DO UPDATE SET
		   chat_id      = excluded.chat_id,
		   chat_type    = excluded.chat_type,
		   chat_title   = excluded.chat_title,
		   connected_at = excluded.connected_at`,
		conn.UserID, conn.ChatID, conn.ChatType, conn.ChatTitle, conn.ConnectedAt.Unix(),
	)
	if err != nil {
		return fmt.Errorf("upsert admin_connections %d: %w", conn.UserID, err)
	}
	return nil
}

// Delete removes the active DM connection for userID.
// It returns true if a connection row existed and was deleted.
func (r *ConnectionRepo) Delete(ctx context.Context, userID int64) (bool, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM admin_connections WHERE user_id = ?`, userID)
	if err != nil {
		return false, fmt.Errorf("delete admin_connections %d: %w", userID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}
