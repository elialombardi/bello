import NotificationsOutlinedIcon from '@mui/icons-material/NotificationsOutlined';
import { Alert, Badge, Box, Button, IconButton, Link, Popover, Stack, Tooltip, Typography } from '@mui/material';
import { useInfiniteQuery, useMutation, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { Link as RouterLink } from 'react-router';
import { errorMessage, notificationsApi, type InboxNotification } from './api';
import { LoadError, Loading } from './ui';

const timeFormat = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' });

function notificationText(item: InboxNotification) {
  switch (item.event) {
    case 'board_subscribed': return `You were added to ${item.board_title}.`;
    case 'card_assigned': return `You were assigned ${item.card_title} on ${item.board_title}.`;
    case 'comment_mentioned': return `${item.sender_name} mentioned you on ${item.card_title} in ${item.board_title}.`;
  }
}

export function NavbarNotifications({ userId }: { userId: string }) {
  const [anchor, setAnchor] = useState<HTMLButtonElement | null>(null);
  const query = useQueryClient();
  const queryKey = ['workspace', userId, 'inbox'] as const;
  const inbox = useInfiniteQuery({
    queryKey,
    initialPageParam: null as string | null,
    queryFn: ({ pageParam, signal }) => notificationsApi.list(pageParam, signal),
    getNextPageParam: (page) => page.before,
    refetchInterval: 15_000,
  });
  const toggle = useMutation({
    mutationFn: notificationsApi.setSeen,
    onSuccess: () => query.invalidateQueries({ queryKey }),
  });
  const unseen = inbox.data?.pages[0]?.unseen;
  const label = unseen ? `Notifications (${unseen} unseen)` : 'Notifications';

  return (
    <>
      <Tooltip title={label}>
        <IconButton color="inherit" aria-label={label} aria-haspopup="dialog"
          aria-expanded={Boolean(anchor)} aria-controls={anchor ? 'notification-inbox' : undefined}
          onClick={(event) => {
            setAnchor(event.currentTarget);
            void inbox.refetch({ cancelRefetch: false });
          }}>
          <Badge color="primary" badgeContent={unseen}><NotificationsOutlinedIcon /></Badge>
        </IconButton>
      </Tooltip>
      <Popover open={Boolean(anchor)} anchorEl={anchor} onClose={() => setAnchor(null)}
        anchorOrigin={{ vertical: 'bottom', horizontal: 'right' }}
        transformOrigin={{ vertical: 'top', horizontal: 'right' }}
        slotProps={{ paper: {
          id: 'notification-inbox', role: 'dialog', 'aria-labelledby': 'notification-title',
          sx: { width: 'min(400px, calc(100vw - 32px))', maxHeight: 'min(480px, 70vh)' },
        } }}>
        <Stack spacing={1.5} sx={{ p: 2 }}>
          <Typography id="notification-title" variant="h6">Notifications</Typography>
          {inbox.isPending && <Loading label="Loading notifications" />}
          {inbox.isError && <LoadError error={inbox.error}
            retry={() => void (inbox.isFetchNextPageError ? inbox.fetchNextPage() : inbox.refetch())} />}
          {toggle.isError && <Alert severity="error">{errorMessage(toggle.error)}</Alert>}
          {inbox.data?.pages[0]?.notifications.length === 0 &&
            <Typography color="text.secondary">No notifications yet.</Typography>}
          {inbox.data?.pages.flatMap((page) => page.notifications.map((item) => {
            const search = item.card_id ? `?${new URLSearchParams({
              card: item.card_id, ...(item.event === 'comment_mentioned' ? { comments: '1' } : {}),
            })}` : '';
            return (
              <Box key={item.id} sx={{ p: 1.25, border: 1, borderColor: 'divider', borderRadius: 1,
                bgcolor: item.seen ? 'transparent' : 'action.selected' }}>
                <Link component={RouterLink} to={`/boards/${item.board_id}${search}`} color="inherit" underline="hover"
                  onClick={() => setAnchor(null)} sx={{ display: 'block', overflowWrap: 'anywhere',
                    fontWeight: item.seen ? 'regular' : 'bold' }}>
                  {notificationText(item)}
                </Link>
                <Stack direction="row" spacing={1} sx={{ alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap' }}>
                  <Typography component="time" dateTime={item.created_at} variant="caption" color="text.secondary">
                    {timeFormat.format(new Date(item.created_at))}
                  </Typography>
                  <Button size="small" disabled={toggle.isPending} onClick={() => toggle.mutate({ id: item.id, seen: !item.seen })}>
                    {item.seen ? 'Mark unseen' : 'Mark seen'}
                  </Button>
                </Stack>
              </Box>
            );
          }))}
          {inbox.hasNextPage && <Button disabled={inbox.isFetching} onClick={() => void inbox.fetchNextPage()}>Load more</Button>}
        </Stack>
      </Popover>
    </>
  );
}
