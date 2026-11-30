import ChatOutlinedIcon from '@mui/icons-material/ChatOutlined';
import CloseIcon from '@mui/icons-material/Close';
import SendOutlinedIcon from '@mui/icons-material/SendOutlined';
import {
  Alert, Avatar, Box, Button, Chip, Divider, Drawer, IconButton, List, ListItem, Stack,
  TextField, Tooltip, Typography,
} from '@mui/material';
import { useId, useLayoutEffect, useRef, useState, type FormEvent } from 'react';
import type { ChatMessage, User } from './api';
import { LoadError, Loading } from './ui';
import { useBoardChat } from './useBoardChat';

const formatTime = new Intl.DateTimeFormat(undefined, { dateStyle: 'short', timeStyle: 'short' });
const maxMessage = 2000;

export function BoardChat({ boardId, user }: { boardId: string; user: User }) {
  const [open, setOpen] = useState(false);
  const [draft, setDraft] = useState('');
  const [error, setError] = useState('');
  const [sending, setSending] = useState(false);
  const { history, messages, status, unavailable, send } = useBoardChat(user.id, boardId, open);
  const titleId = useId();
  const length = [...draft.trim()].length;
  const connected = !unavailable && status === 'connected';

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (sending || !connected || !length || length > maxMessage) return;
    setError('');
    setSending(true);
    const text = draft;
    try {
      await send(text.trim());
      setDraft((value) => value === text ? '' : value);
    } catch (error) {
      setError(error instanceof Error ? error.message : 'Chat could not send this message.');
    } finally {
      setSending(false);
    }
  }

  return (
    <>
      <Button startIcon={<ChatOutlinedIcon />} onClick={() => setOpen(true)}>Chat</Button>
      <Drawer anchor="right" open={open} onClose={() => setOpen(false)} slotProps={{
        paper: { role: 'dialog', 'aria-labelledby': titleId, sx: { width: 'min(100vw, 440px)' } },
      }}>
        <Stack sx={{ height: '100%', minHeight: 0 }}>
          <Stack direction="row" spacing={1} sx={{ p: 2, alignItems: 'center' }}>
            <Typography id={titleId} component="h2" variant="h6" sx={{ flex: 1 }}>Board chat</Typography>
            <Chip size="small" color={connected ? 'success' : 'default'} aria-live="polite"
              label={unavailable ? 'Unavailable' : status === 'connected' ? 'Connected' : status === 'reconnecting' ? 'Reconnecting' : 'Connecting'} />
            <Tooltip title="Close chat">
              <IconButton aria-label="Close chat" onClick={() => setOpen(false)}><CloseIcon /></IconButton>
            </Tooltip>
          </Stack>
          <Divider />
          {history.isError && <Box sx={{ px: 2 }}><LoadError error={history.error} retry={!unavailable ? () => void history.refetch() : undefined} /></Box>}
          {history.isPending && open && messages.length === 0 && <Loading label="Loading messages" />}
          <ChatMessages messages={messages} userId={user.id} showEmpty={history.isSuccess && messages.length === 0} />
          <Divider />
          <Stack component="form" onSubmit={submit} spacing={1.5} sx={{ p: 2 }}>
            {error && <Alert severity="error" onClose={() => setError('')}>{error}</Alert>}
            <TextField
              label="Message"
              value={draft}
              multiline
              minRows={2}
              maxRows={5}
              disabled={unavailable}
              error={length > maxMessage}
              helperText={length > maxMessage ? `Use at most ${maxMessage} characters.` : 'Enter sends. Shift+Enter adds a line.'}
              onChange={(event) => setDraft(event.target.value)}
              onKeyDown={(event) => {
                if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing) {
                  event.preventDefault();
                  event.currentTarget.closest('form')?.requestSubmit();
                }
              }}
              slotProps={{ htmlInput: { maxLength: 2 * maxMessage } }}
            />
            <Button type="submit" variant="contained" endIcon={<SendOutlinedIcon />}
              disabled={!connected || !length || length > maxMessage} loading={sending} sx={{ alignSelf: 'flex-end' }}>
              Send
            </Button>
          </Stack>
        </Stack>
      </Drawer>
    </>
  );
}

function ChatMessages({ messages, userId, showEmpty }: { messages: ChatMessage[]; userId: string; showEmpty: boolean }) {
  const scroll = useRef<HTMLDivElement>(null);
  const atBottom = useRef(true);
  useLayoutEffect(() => {
    const element = scroll.current;
    if (element && atBottom.current) element.scrollTop = element.scrollHeight;
  }, [messages]);
  return (
    <Box
      ref={scroll}
      role="log"
      aria-label="Chat messages"
      onScroll={({ currentTarget: node }) => {
        atBottom.current = node.scrollHeight - node.scrollTop - node.clientHeight < 64;
      }}
      sx={{ flex: 1, minHeight: 0, overflowY: 'auto' }}
    >
      {showEmpty && <Typography color="text.secondary" sx={{ p: 2 }}>No messages yet. Start the conversation.</Typography>}
      <List component="ol" disablePadding>
        {messages.map(({ id, userId: sender, username, message, timestamp }) => (
          <ListItem component="li" key={id} sx={{ alignItems: 'flex-start', gap: 1.5, py: 1.5 }}>
            <Avatar aria-hidden="true" sx={{ width: 32, height: 32, fontSize: '0.8rem', bgcolor: 'primary.main', color: 'primary.contrastText' }}>
              {username.slice(0, 2).toUpperCase()}
            </Avatar>
            <Box sx={{ minWidth: 0, flex: 1 }}>
              <Stack direction="row" useFlexGap spacing={1} sx={{ flexWrap: 'wrap', alignItems: 'baseline' }}>
                <Typography variant="body2" sx={{ fontWeight: 700 }}>{username}{sender === userId ? ' (you)' : ''}</Typography>
                <Typography component="time" dateTime={timestamp} variant="caption" color="text.secondary">
                  {formatTime.format(new Date(timestamp))}
                </Typography>
              </Stack>
              <Typography variant="body2" sx={{ whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }}>{message}</Typography>
            </Box>
          </ListItem>
        ))}
      </List>
    </Box>
  );
}
