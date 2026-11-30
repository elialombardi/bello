export interface Member {
  id: string;
  username: string;
}

export type UserRole = 'user' | 'administrator';

export interface RoleAccount extends Member {
  role: UserRole;
}

export interface User extends RoleAccount {
  email: string;
}

export interface BoardSummary {
  id: string;
  title: string;
  owner_id: string;
}

export interface Card {
  id: string;
  list_id: string;
  title: string;
  description: string;
  assignee_id: string;
  due_date: string | null;
  attachment_links?: { name: string; url: string }[];
  position: number;
}

export interface BoardList {
  id: string;
  board_id: string;
  title: string;
  position: number;
  cards: Card[];
}

export interface Board extends BoardSummary {
  members: Member[];
  lists: BoardList[];
}

export type CardFields = Pick<Card, 'title' | 'description' | 'assignee_id' | 'due_date'>;

export interface ChatMessage {
  id: string;
  sequence: number;
  userId: string;
  username: string;
  boardId: string;
  message: string;
  timestamp: string;
}

export interface CardComment {
  id: string;
  author: Member;
  body: string;
  mentions: string[];
  images: { id: string; filename: string }[];
  created_at: string;
  edited_at?: string;
  imported_author?: string;
}

interface CardCommentPage {
  comments: CardComment[];
  before?: string;
  images_enabled: boolean;
}

export interface NotificationPreferences {
  email_enabled: boolean;
  email_chat_alerts: boolean;
  telegram_chat_alerts: boolean;
}

export interface NotificationSettings extends NotificationPreferences {
  email_configured: boolean;
  telegram_configured: boolean;
  telegram_linked: boolean;
  telegram_bot_username?: string;
  telegram_username?: string;
}

export interface InboxNotification {
  id: string;
  board_id: string;
  card_id?: string;
  event: 'board_subscribed' | 'card_assigned' | 'comment_mentioned';
  board_title: string;
  card_title?: string;
  sender_name?: string;
  seen: boolean;
  created_at: string;
}

interface NotificationPage {
  notifications: InboxNotification[];
  unseen: number;
  before?: string;
}

export class ApiError extends Error {
  constructor(
    public status: number,
    message: string,
    public sessionRequired: boolean,
  ) {
    super(message);
    this.name = 'ApiError';
  }
}

export function errorMessage(error: unknown) {
  if (error instanceof ApiError) return error.message;
  return 'Could not complete the request. Check your connection and try again.';
}

async function request<T = void>(
  path: string,
  {
    method = 'GET',
    body,
    signal,
    sessionRequired = true,
  }: {
    method?: string;
    body?: unknown;
    signal?: AbortSignal;
    sessionRequired?: boolean;
  } = {},
): Promise<T> {
  const response = await fetch(`/api${path}`, {
    method,
    credentials: 'same-origin',
    headers: body === undefined || body instanceof FormData ? undefined : { 'Content-Type': 'application/json' },
    body: body === undefined || body instanceof FormData ? body : JSON.stringify(body),
    signal,
  });
  if (!response.ok) {
    const payload = await response.json().catch(() => null);
    throw new ApiError(
      response.status,
      typeof payload?.error === 'string' ? payload.error : `Request failed (${response.status}).`,
      sessionRequired,
    );
  }
  return response.status === 204 ? (undefined as T) : response.json();
}

export const sessionKey = ['session'] as const;
export const boardsKey = (userId: string) => ['workspace', userId, 'boards'] as const;
export const boardKey = (userId: string, id: string) => ['workspace', userId, 'board', id] as const;

export const authApi = {
  async me(signal: AbortSignal) {
    try {
      return await request<User>('/auth/me', { signal, sessionRequired: false });
    } catch (error) {
      if (error instanceof ApiError && error.status === 401) return null;
      throw error;
    }
  },
  login(email: string, password: string) {
    return request<User>('/auth/login', { method: 'POST', body: { email, password }, sessionRequired: false });
  },
  register(username: string, email: string, password: string) {
    return request<User>('/auth/register', { method: 'POST', body: { username, email, password }, sessionRequired: false });
  },
  logout() {
    return request('/auth/logout', { method: 'POST', sessionRequired: false });
  },
};

const roleAccountPath = (username: string) => `/admin/users/${encodeURIComponent(username)}`;

export const rolesApi = {
  find: (username: string) => request<RoleAccount>(roleAccountPath(username)),
  update: (username: string, role: UserRole) =>
    request<RoleAccount>(roleAccountPath(username), { method: 'PATCH', body: { role } }),
};

interface TrelloImportPreview {
  name: string;
  lists: number;
  cards: number;
  comments: number;
  attachments: number;
  skipped_links: number;
  members: { id: string; username: string; fullName: string }[];
}

export const trelloImportApi = {
  preview: (board: unknown) => request<TrelloImportPreview>('/import/trello/preview', { method: 'POST', body: { board } }),
  import: (board: unknown, member_map: Record<string, string>) =>
    request<BoardSummary>('/import/trello', { method: 'POST', body: { board, member_map } }),
};

const boardPath = (id: string) => `/boards/${encodeURIComponent(id)}`;
const listsPath = (id: string) => `${boardPath(id)}/lists`;
const listPath = (board: string, list: string) => `${listsPath(board)}/${encodeURIComponent(list)}`;
const cardsPath = (board: string, list: string) => `${listPath(board, list)}/cards`;
const cardPath = (board: string, list: string, card: string) => `${cardsPath(board, list)}/${encodeURIComponent(card)}`;

export const boardsApi = {
  list: (signal: AbortSignal) => request<BoardSummary[]>('/boards', { signal }),
  get: (board: string, signal: AbortSignal) => request<Board>(boardPath(board), { signal }),
  create: (title: string) => request<BoardSummary>('/boards', { method: 'POST', body: { title } }),
  rename: (board: string, title: string) => request<BoardSummary>(boardPath(board), { method: 'PATCH', body: { title } }),
  remove: (board: string) => request(boardPath(board), { method: 'DELETE' }),
  inviteCandidates: (board: string, prefix: string, signal: AbortSignal) =>
    request<Member[]>(`${boardPath(board)}/invite-candidates?${new URLSearchParams({ q: prefix })}`, { signal }),
  invite: (board: string, username: string) =>
    request<Member>(`${boardPath(board)}/members`, { method: 'POST', body: { username } }),
  createList: (board: string, title: string) =>
    request<BoardList>(listsPath(board), { method: 'POST', body: { title } }),
  updateList: (board: string, list: string, body: { title: string } | { position: number }) =>
    request<BoardList>(listPath(board, list), { method: 'PATCH', body }),
  removeList: (board: string, list: string) => request(listPath(board, list), { method: 'DELETE' }),
  createCard: (board: string, list: string, body: CardFields) =>
    request<Card>(cardsPath(board, list), { method: 'POST', body }),
  updateCard: (board: string, list: string, card: string, body: Partial<CardFields & Pick<Card, 'list_id' | 'position'>>) =>
    request<Card>(cardPath(board, list, card), { method: 'PATCH', body }),
  removeCard: (board: string, list: string, card: string) => request(cardPath(board, list, card), { method: 'DELETE' }),
};

export const chatApi = {
  history: (board: string, signal: AbortSignal) => request<ChatMessage[]>(`${boardPath(board)}/chat/messages`, { signal }),
};

const commentsPath = (board: string, card: string) => `${boardPath(board)}/cards/${encodeURIComponent(card)}/comments`;

export const commentsApi = {
  list: (board: string, card: string, before: string | null, signal: AbortSignal) =>
    request<CardCommentPage>(commentsPath(board, card) + (before ? `?${new URLSearchParams({ before })}` : ''), { signal }),
  create: (board: string, card: string, text: string, images: File[]) => {
    const form = new FormData();
    form.set('body', text);
    for (const image of images) form.append('images', image);
    return request<CardComment>(commentsPath(board, card), { method: 'POST', body: form });
  },
  edit: (board: string, card: string, comment: string, body: string) =>
    request<CardComment>(`${commentsPath(board, card)}/${encodeURIComponent(comment)}`, { method: 'PATCH', body: { body } }),
  imageURL: (board: string, card: string, comment: string, image: string) =>
    `/api${commentsPath(board, card)}/${encodeURIComponent(comment)}/images/${encodeURIComponent(image)}`,
};

export const settingsApi = {
  get: (signal: AbortSignal) => request<NotificationSettings>('/settings/notifications', { signal }),
  update: (body: Partial<NotificationPreferences>) =>
    request<NotificationSettings>('/settings/notifications', { method: 'PATCH', body }),
  linkTelegram: () => request<{ url: string }>('/settings/telegram/link', { method: 'POST' }),
  unlinkTelegram: () => request('/settings/telegram/link', { method: 'DELETE' }),
  testTelegram: () => request<{ id: string; status: string }>('/settings/telegram/test', { method: 'POST' }),
};

export const notificationsApi = {
  list: (before: string | null, signal: AbortSignal) =>
    request<NotificationPage>('/notifications' + (before ? `?${new URLSearchParams({ before })}` : ''), { signal }),
  setSeen: ({ id, seen }: Pick<InboxNotification, 'id' | 'seen'>) =>
    request(`/notifications/${encodeURIComponent(id)}`, { method: 'PATCH', body: { seen } }),
};
