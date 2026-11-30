package store

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type UserRole string

const (
	RoleUser          UserRole = "user"
	RoleAdministrator UserRole = "administrator"
)

type User struct {
	ID                  uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	Username            string     `gorm:"type:varchar(32);not null;uniqueIndex" json:"username"`
	Email               string     `gorm:"type:varchar(254);not null;uniqueIndex" json:"email"`
	Role                UserRole   `gorm:"type:varchar(16);not null;default:user;check:users_role_valid,role IN ('user','administrator')" json:"role"`
	PasswordHash        string     `gorm:"not null" json:"-"`
	EmailNotifications  bool       `gorm:"not null;default:false" json:"-"`
	EmailChatAlerts     bool       `gorm:"not null;default:false" json:"-"`
	TelegramChatAlerts  bool       `gorm:"not null;default:false" json:"-"`
	TelegramChatID      *int64     `gorm:"uniqueIndex" json:"-"`
	TelegramUsername    string     `gorm:"type:varchar(64);not null;default:''" json:"-"`
	TelegramLinkHash    *string    `gorm:"type:varchar(64);uniqueIndex" json:"-"`
	TelegramLinkExpires *time.Time `json:"-"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

type Board struct {
	ID           uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	Title        string    `gorm:"type:varchar(120);not null" json:"title"`
	OwnerID      uuid.UUID `gorm:"type:uuid;not null;index" json:"owner_id"`
	Owner        *User     `gorm:"constraint:OnDelete:RESTRICT" json:"-"`
	Revision     int64     `gorm:"not null;default:1" json:"-"`
	ChatRevision int64     `gorm:"not null;default:0" json:"-"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type BoardMember struct {
	BoardID   uuid.UUID `gorm:"type:uuid;primaryKey;not null"`
	UserID    uuid.UUID `gorm:"type:uuid;primaryKey;not null;index"`
	Board     *Board    `gorm:"constraint:OnDelete:CASCADE"`
	User      *User     `gorm:"constraint:OnDelete:RESTRICT"`
	CreatedAt time.Time
}

type List struct {
	ID        uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	BoardID   uuid.UUID `gorm:"type:uuid;not null;index:idx_lists_board_position,priority:1" json:"board_id"`
	Board     *Board    `gorm:"constraint:OnDelete:CASCADE" json:"-"`
	Title     string    `gorm:"type:varchar(120);not null" json:"title"`
	Position  int       `gorm:"not null;index:idx_lists_board_position,priority:2;check:lists_position_nonnegative,position >= 0" json:"position"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type AttachmentLink struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type Card struct {
	ID              uuid.UUID        `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	ListID          uuid.UUID        `gorm:"type:uuid;not null;index:idx_cards_list_position,priority:1" json:"list_id"`
	List            *List            `gorm:"constraint:OnDelete:CASCADE" json:"-"`
	AssigneeID      uuid.UUID        `gorm:"type:uuid;not null;index" json:"assignee_id"`
	Assignee        *User            `gorm:"constraint:OnDelete:RESTRICT" json:"-"`
	Title           string           `gorm:"type:varchar(120);not null" json:"title"`
	Description     string           `gorm:"type:text;not null" json:"description"`
	DueDate         *time.Time       `json:"due_date"`
	AttachmentLinks []AttachmentLink `gorm:"type:jsonb;serializer:json" json:"attachment_links,omitempty"`
	Position        int              `gorm:"not null;index:idx_cards_list_position,priority:2;check:cards_position_nonnegative,position >= 0" json:"position"`
	CreatedAt       time.Time        `json:"created_at"`
	UpdatedAt       time.Time        `json:"updated_at"`
}

type CardComment struct {
	ID             uuid.UUID          `gorm:"type:uuid;primaryKey;default:gen_random_uuid()"`
	CardID         uuid.UUID          `gorm:"type:uuid;not null;index:idx_card_comments_history,priority:1"`
	Card           *Card              `gorm:"constraint:OnDelete:CASCADE"`
	AuthorID       uuid.UUID          `gorm:"type:uuid;not null;index"`
	Author         *User              `gorm:"constraint:OnDelete:RESTRICT"`
	Body           string             `gorm:"type:text;not null"`
	Mentions       []string           `gorm:"type:jsonb;serializer:json;not null"`
	Images         []CardCommentImage `gorm:"constraint:OnDelete:CASCADE"`
	CreatedAt      time.Time          `gorm:"not null;default:clock_timestamp();autoCreateTime:false;index:idx_card_comments_history,priority:2"`
	EditedAt       *time.Time
	ImportedAuthor string
}

type CardCommentImage struct {
	ID            uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()"`
	CardCommentID uuid.UUID `gorm:"type:uuid;not null;index"`
	ObjectKey     string    `gorm:"type:text;not null;uniqueIndex"`
	Filename      string    `gorm:"type:text;not null"`
	ContentType   string    `gorm:"type:varchar(32);not null"`
	ByteSize      int       `gorm:"not null"`
}

type CommentImageGarbage struct {
	ObjectKey   string    `gorm:"type:text;primaryKey"`
	AvailableAt time.Time `gorm:"not null;index"`
}

type ChatMessage struct {
	ID        uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()"`
	BoardID   uuid.UUID `gorm:"type:uuid;not null;index:idx_chat_board_history,priority:1;uniqueIndex:idx_chat_board_sequence,priority:1"`
	Board     *Board    `gorm:"constraint:OnDelete:CASCADE"`
	UserID    uuid.UUID `gorm:"type:uuid;not null;index"`
	User      *User     `gorm:"constraint:OnDelete:RESTRICT"`
	Message   string    `gorm:"type:text;not null"`
	Sequence  int64     `gorm:"not null;uniqueIndex:idx_chat_board_sequence,priority:2"`
	CreatedAt time.Time `gorm:"not null;default:clock_timestamp();autoCreateTime:false;index:idx_chat_board_history,priority:2"`
}

type Notification struct {
	ID             uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()"`
	UserID         uuid.UUID  `gorm:"type:uuid;not null;index;index:idx_notifications_user_event,priority:1"`
	User           *User      `gorm:"constraint:OnDelete:RESTRICT"`
	BoardID        *uuid.UUID `gorm:"type:uuid;index"`
	Board          *Board     `gorm:"constraint:OnDelete:CASCADE"`
	Event          string     `gorm:"type:varchar(32);not null;index:idx_notifications_user_event,priority:2"`
	Channel        string     `gorm:"type:varchar(16);not null"`
	TelegramChatID *int64
	Status         string     `gorm:"type:varchar(16);not null;default:pending;index:idx_notifications_ready,priority:1"`
	AvailableAt    time.Time  `gorm:"not null;default:clock_timestamp();index:idx_notifications_ready,priority:2"`
	Lease          *uuid.UUID `gorm:"type:uuid"`
	Attempts       int        `gorm:"not null;default:0"`
	BoardTitle     string     `gorm:"type:varchar(120);not null;default:''"`
	CardTitle      string     `gorm:"type:varchar(120);not null;default:''"`
	SenderName     string     `gorm:"type:varchar(32);not null;default:''"`
	LastError      string     `gorm:"type:varchar(120);not null;default:''"`
	CreatedAt      time.Time  `gorm:"index:idx_notifications_user_event,priority:3"`
	UpdatedAt      time.Time
}

type InboxNotification struct {
	ID         uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid();index:idx_inbox_history,priority:3" json:"id"`
	UserID     uuid.UUID  `gorm:"type:uuid;not null;index:idx_inbox_history,priority:1" json:"-"`
	User       *User      `gorm:"constraint:OnDelete:CASCADE" json:"-"`
	BoardID    uuid.UUID  `gorm:"type:uuid;not null;index" json:"board_id"`
	Board      *Board     `gorm:"constraint:OnDelete:CASCADE" json:"-"`
	CardID     *uuid.UUID `gorm:"type:uuid;index" json:"card_id,omitempty"`
	Card       *Card      `gorm:"constraint:OnDelete:CASCADE" json:"-"`
	Event      string     `gorm:"type:varchar(32);not null" json:"event"`
	BoardTitle string     `gorm:"type:varchar(120);not null" json:"board_title"`
	CardTitle  string     `gorm:"type:varchar(120);not null" json:"card_title,omitempty"`
	SenderName string     `gorm:"type:varchar(32);not null" json:"sender_name,omitempty"`
	Seen       bool       `gorm:"not null;default:false" json:"seen"`
	CreatedAt  time.Time  `gorm:"not null;index:idx_inbox_history,priority:2" json:"created_at"`
}

func Migrate(db *gorm.DB) error {
	// Only one backend instance may migrate the shared schema at a time.
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(?)", int64(412006795331)).Error; err != nil {
			return err
		}
		if err := tx.AutoMigrate(&User{}, &Board{}, &BoardMember{}, &List{}, &Card{}, &ChatMessage{}, &Notification{},
			&CardComment{}, &CardCommentImage{}, &CommentImageGarbage{}, &InboxNotification{}); err != nil {
			return err
		}
		if err := tx.Exec(`CREATE OR REPLACE FUNCTION enqueue_comment_image_removal() RETURNS trigger
			LANGUAGE plpgsql AS $$
			BEGIN
				EXECUTE format('INSERT INTO %I.comment_image_garbages (object_key, available_at)
					VALUES ($1, clock_timestamp()) ON CONFLICT (object_key) DO NOTHING', TG_TABLE_SCHEMA)
				USING OLD.object_key;
				RETURN OLD;
			END;
			$$`).Error; err != nil {
			return err
		}
		return tx.Exec(`CREATE OR REPLACE TRIGGER remove_comment_image AFTER DELETE ON card_comment_images
			FOR EACH ROW EXECUTE FUNCTION enqueue_comment_image_removal()`).Error
	})
}
