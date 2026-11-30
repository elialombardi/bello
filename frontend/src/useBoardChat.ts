import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useEffect, useMemo, useRef, useState } from 'react';
import { ApiError, chatApi, sessionKey, type ChatMessage } from './api';

const historyLimit = 50;
const recentHistoryKey = (user: string, board: string) => ['workspace', user, 'chat', board] as const;

type Status = 'connecting' | 'connected' | 'reconnecting';

type Pending = {
  id: string;
  timer: number;
  resolve: () => void;
  reject: (error: Error) => void;
};

function record(value: unknown): Record<string, unknown> | null {
  return value !== null && typeof value === 'object' ? value as Record<string, unknown> : null;
}

function asMessage(value: unknown, board: string): ChatMessage | null {
  const data = record(value);
  if (!data || data.boardId !== board || typeof data.id !== 'string' || typeof data.userId !== 'string'
    || typeof data.sequence !== 'number' || !Number.isSafeInteger(data.sequence) || data.sequence < 1
    || typeof data.username !== 'string' || typeof data.message !== 'string' || typeof data.timestamp !== 'string'
    || !Number.isFinite(Date.parse(data.timestamp))) {
    return null;
  }
  return {
    id: data.id, sequence: data.sequence, userId: data.userId, username: data.username,
    boardId: board, message: data.message, timestamp: data.timestamp,
  };
}

function merge(...lists: readonly ChatMessage[][]): ChatMessage[] {
  const byId = new Map<string, ChatMessage>();
  for (const list of lists) {
    for (const event of list) byId.set(event.id, event);
  }
  return [...byId.values()].sort((left, right) => left.sequence - right.sequence).slice(-historyLimit);
}

export function useBoardChat(user: string, board: string, enabled: boolean) {
  const query = useQueryClient();
  const [status, setStatus] = useState<Status>('connecting');
  const [live, setLive] = useState<ChatMessage[]>([]);
  const connection = useRef<WebSocket | null>(null);
  const ready = useRef(false);
  const pending = useRef<Pending | null>(null);
  const nextRequest = useRef(0);
  const history = useQuery({
    queryKey: recentHistoryKey(user, board),
    queryFn: ({ signal }) => chatApi.history(board, signal),
    enabled,
    refetchInterval: enabled ? 30_000 : false,
  });
  const unavailable = history.error instanceof ApiError && [403, 404].includes(history.error.status);

  useEffect(() => {
    if (!enabled || unavailable) return;
    let disposed = false;
    let attempts = 0;
    let reconnectTimer: number | undefined;
    let readyTimer: number | undefined;

    function finish(error?: Error) {
      const request = pending.current;
      if (!request) return;
      pending.current = null;
      window.clearTimeout(request.timer);
      if (error) request.reject(error);
      else request.resolve();
    }

    function addEvent(event: ChatMessage) {
      setLive((current) => current.some(({ id }) => id === event.id) ? current : merge(current, [event]));
    }

    function reconnect() {
      if (disposed) return;
      setStatus('reconnecting');
      const delay = Math.min(15_000, 500 * 2 ** Math.min(attempts++, 5));
      reconnectTimer = window.setTimeout(connect, delay * (0.8 + Math.random() * 0.2));
    }

    function connect() {
      const url = new URL(`/ws/chat/${encodeURIComponent(board)}`, window.location.href);
      url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:';
      let socket: WebSocket;
      try {
        socket = new WebSocket(url);
      } catch {
        reconnect();
        return;
      }
      connection.current = socket;
      readyTimer = window.setTimeout(() => socket.close(), 8000);
      socket.onmessage = ({ data }) => {
        if (disposed || connection.current !== socket || typeof data !== 'string') return;
        let decoded: unknown;
        try {
          decoded = JSON.parse(data);
        } catch {
          return;
        }
        const message = asMessage(decoded, board);
        if (message) {
          addEvent(message);
          return;
        }
        const control = record(decoded);
        if (!control) return;
        if (control.type === 'ready') {
          window.clearTimeout(readyTimer);
          ready.current = true;
          attempts = 0;
          setStatus('connected');
          void query.invalidateQueries({ queryKey: recentHistoryKey(user, board) });
          return;
        }
        if (control.type === 'sent') {
          const sent = asMessage(control.event, board);
          if (sent) {
            addEvent(sent);
            if (pending.current?.id === control.requestId) finish();
          }
        } else if (control.type === 'error' && pending.current?.id === control.requestId) {
          finish(new Error(typeof control.message === 'string' ? control.message : 'Chat could not send this message.'));
        }
      };
      socket.onclose = ({ code, reason }) => {
        if (disposed || connection.current !== socket) return;
        window.clearTimeout(readyTimer);
        ready.current = false;
        connection.current = null;
        finish(new Error('Delivery was not confirmed. Check the chat before retrying.'));
        if (code === 1008) {
          const key = reason === 'session expired' ? sessionKey : recentHistoryKey(user, board);
          void query.invalidateQueries({ queryKey: key });
        }
        reconnect();
      };
    }

    setStatus('connecting');
    connect();
    return () => {
      disposed = true;
      window.clearTimeout(reconnectTimer);
      window.clearTimeout(readyTimer);
      ready.current = false;
      const socket = connection.current;
      connection.current = null;
      if (socket && socket.readyState < WebSocket.CLOSING) socket.close();
      finish(new Error('Delivery was not confirmed. Check the chat before retrying.'));
    };
  }, [board, enabled, query, unavailable, user]);

  const messages = useMemo(() => unavailable ? [] : merge(history.data ?? [], live), [history.data, live, unavailable]);

  function send(message: string): Promise<void> {
    const socket = connection.current;
    if (!ready.current || !socket || socket.readyState !== WebSocket.OPEN) {
      return Promise.reject(new Error('Chat is not connected yet.'));
    }
    if (pending.current) return Promise.reject(new Error('Another message is still being sent.'));
    const id = String(++nextRequest.current);
    return new Promise((resolve, reject) => {
      const timer = window.setTimeout(() => {
        pending.current = null;
        reject(new Error('Delivery was not confirmed. Check the chat before retrying.'));
        void query.invalidateQueries({ queryKey: recentHistoryKey(user, board) });
      }, 8000);
      pending.current = { id, timer, resolve, reject };
      try {
        socket.send(JSON.stringify({ message, requestId: id }));
      } catch {
        window.clearTimeout(timer);
        pending.current = null;
        reject(new Error('Chat could not send this message.'));
      }
    });
  }

  return { history, messages, send, status, unavailable };
}
