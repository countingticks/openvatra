package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// AttachmentRow is one uploaded file. ChatID and TextPath are "" when NULL (pending, no text).
type AttachmentRow struct {
	ID, ChatID, Kind, Name, Mime, TextPath string
	Size                                   int64
	Tokens                                 int
	CreatedAt                              int64 // Unix ms
	ClaimedAt                              int64 // Unix ms; 0 = never sent
}

const attachmentColumns = `id, chat_id, kind, name, mime, size, tokens, text_path, created_at, claimed_at`

func scanAttachment(row interface{ Scan(...any) error }) (AttachmentRow, error) {
	var r AttachmentRow
	var chatID, textPath sql.NullString
	var claimedAt sql.NullInt64
	err := row.Scan(&r.ID, &chatID, &r.Kind, &r.Name, &r.Mime, &r.Size, &r.Tokens, &textPath, &r.CreatedAt, &claimedAt)
	r.ChatID, r.TextPath, r.ClaimedAt = chatID.String, textPath.String, claimedAt.Int64
	return r, err
}

func nullable(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

func nullableInt(n int64) sql.NullInt64 { return sql.NullInt64{Int64: n, Valid: n != 0} }

// InsertAttachment adds the row.
func (s *Store) InsertAttachment(ctx context.Context, r AttachmentRow) error {
	if s.readOnly != nil {
		return ErrReadOnly
	}
	_, err := s.writer().ExecContext(ctx, `INSERT INTO attachments (`+attachmentColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, nullable(r.ChatID), r.Kind, r.Name, r.Mime, r.Size, r.Tokens, nullable(r.TextPath), r.CreatedAt,
		nullableInt(r.ClaimedAt))
	if err != nil {
		return fmt.Errorf("insert attachment: %w", err)
	}
	return nil
}

// Attachment returns the row, or ErrNotFound.
func (s *Store) Attachment(ctx context.Context, id string) (AttachmentRow, error) {
	r, err := scanAttachment(s.reader().QueryRowContext(ctx,
		`SELECT `+attachmentColumns+` FROM attachments WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return AttachmentRow{}, ErrNotFound
	}
	if err != nil {
		return AttachmentRow{}, fmt.Errorf("attachment: %w", err)
	}
	return r, nil
}

// SetAttachmentChat moves the row to a chat with its new text path; no row → ErrNotFound.
func (s *Store) SetAttachmentChat(ctx context.Context, id, chatID, textPath string) error {
	return s.updateAttachment(ctx, "set attachment chat", `UPDATE attachments SET chat_id = ?, text_path = ? WHERE id = ?`,
		nullable(chatID), nullable(textPath), id)
}

// SetAttachmentTextPath changes where the row's text is; no row → ErrNotFound.
func (s *Store) SetAttachmentTextPath(ctx context.Context, id, textPath string) error {
	return s.updateAttachment(ctx, "set attachment text path", `UPDATE attachments SET text_path = ? WHERE id = ?`,
		nullable(textPath), id)
}

func (s *Store) updateAttachment(ctx context.Context, verb, query string, args ...any) error {
	if s.readOnly != nil {
		return ErrReadOnly
	}
	res, err := s.writer().ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("%s: %w", verb, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s: %w", verb, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// TakeUnclaimedAttachments deletes every row no input names that was created before the given Unix ms, pending and
// chat ones alike, and returns them oldest first, then by id. Picking and deleting is one statement, so a claim
// committed first always keeps its row.
func (s *Store) TakeUnclaimedAttachments(ctx context.Context, before int64) ([]AttachmentRow, error) {
	if s.readOnly != nil {
		return nil, ErrReadOnly
	}
	out, err := attachmentsOf(ctx, s.writer(), "take unclaimed attachments", `DELETE FROM attachments
		WHERE claimed_at IS NULL AND created_at < ? RETURNING `+attachmentColumns, before)
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt < out[j].CreatedAt
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// ErrAttachmentClaimed is a delete of a row a sent message names.
var ErrAttachmentClaimed = errors.New("attachment is part of a sent message")

// DeleteUnclaimedAttachment deletes the row, in one statement, only when no input names it, and returns it; no row
// → ErrNotFound; claimed → ErrAttachmentClaimed and the row stays.
func (s *Store) DeleteUnclaimedAttachment(ctx context.Context, id string) (AttachmentRow, error) {
	if s.readOnly != nil {
		return AttachmentRow{}, ErrReadOnly
	}
	r, err := scanAttachment(s.writer().QueryRowContext(ctx, `DELETE FROM attachments
		WHERE id = ? AND claimed_at IS NULL RETURNING `+attachmentColumns, id))
	if errors.Is(err, sql.ErrNoRows) {
		if _, err := s.Attachment(ctx, id); err != nil {
			return AttachmentRow{}, err
		}
		return AttachmentRow{}, ErrAttachmentClaimed
	}
	if err != nil {
		return AttachmentRow{}, fmt.Errorf("delete unclaimed attachment: %w", err)
	}
	return r, nil
}

// ChatAttachments lists a chat's rows, oldest first, then by id.
func (s *Store) ChatAttachments(ctx context.Context, chatID string) ([]AttachmentRow, error) {
	return attachmentsOf(ctx, s.reader(), "chat attachments", `SELECT `+attachmentColumns+` FROM attachments
		WHERE chat_id = ? ORDER BY created_at, id`, chatID)
}

func attachmentsOf(ctx context.Context, db *sql.DB, verb, query string, args ...any) ([]AttachmentRow, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", verb, err)
	}
	defer rows.Close()
	var out []AttachmentRow
	for rows.Next() {
		r, err := scanAttachment(rows)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", verb, err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", verb, err)
	}
	return out, nil
}

// DeleteAttachments removes the named rows; unknown ids are not an error.
func (s *Store) DeleteAttachments(ctx context.Context, ids []string) error {
	if s.readOnly != nil {
		return ErrReadOnly
	}
	if len(ids) == 0 {
		return nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	marks := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	if _, err := s.writer().ExecContext(ctx, `DELETE FROM attachments WHERE id IN (`+marks+`)`, args...); err != nil {
		return fmt.Errorf("delete attachments: %w", err)
	}
	return nil
}
