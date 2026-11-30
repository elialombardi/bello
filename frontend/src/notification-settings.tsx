import { Alert, Button, FormControlLabel, Grid, Paper, Snackbar, Stack, Switch, Typography } from '@mui/material';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useEffect, useState } from 'react';
import { errorMessage, settingsApi } from './api';
import { LoadError, Loading } from './ui';

export function NotificationSettingsPanel({ userId }: { userId: string }) {
  const key = ['workspace', userId, 'notifications'] as const;
  const client = useQueryClient();
  const [link, setLink] = useState<string>();
  const [notice, setNotice] = useState('');
  const settings = useQuery({
    queryKey: key,
    queryFn: ({ signal }) => settingsApi.get(signal),
    refetchInterval: ({ state: { data } }) => {
      if (link && !data?.telegram_linked) return 2_000;
      return data?.telegram_configured && !data.telegram_bot_username ? 5_000 : false;
    },
  });
  const preferences = useMutation({
    mutationFn: settingsApi.update,
    onSuccess: async (value) => {
      await client.cancelQueries({ queryKey: key });
      client.setQueryData(key, value);
    },
  });
  const telegram = useMutation({
    mutationFn: async (action: 'link' | 'unlink' | 'test') => {
      if (action === 'link') return (await settingsApi.linkTelegram()).url;
      if (action === 'unlink') await settingsApi.unlinkTelegram();
      else await settingsApi.testTelegram();
    },
    onSuccess: async (url, action) => {
      if (action === 'link') setLink(url);
      if (action === 'unlink') {
        setLink(undefined);
        await client.invalidateQueries({ queryKey: key });
      }
      if (action === 'test') setNotice('Telegram test notification queued.');
    },
  });

  useEffect(() => {
    if (!link) return;
    const timeout = window.setTimeout(() => setLink(undefined), 10 * 60_000);
    return () => window.clearTimeout(timeout);
  }, [link]);

  if (settings.isPending) return <Loading label="Loading notification settings" />;
  if (!settings.data) return <LoadError error={settings.error} retry={() => void settings.refetch()} />;
  const data = settings.data;
  const busy = preferences.isPending || telegram.isPending;
  const failure = preferences.error ?? telegram.error;
  return (
    <Stack spacing={2}>
      <Typography component="h2" variant="h5">Notifications</Typography>
      {failure && <Alert severity="error" onClose={() => { preferences.reset(); telegram.reset(); }}>{errorMessage(failure)}</Alert>}
      <Grid container spacing={2}>
        <Grid size={{ xs: 12, md: 6 }}>
          <Paper variant="outlined" sx={{ p: { xs: 2, sm: 3 }, height: '100%' }}>
            <Stack spacing={1}>
              <Typography component="h3" variant="h6">Email</Typography>
              {!data.email_configured && <Alert severity="info">Email delivery is not configured on this server.</Alert>}
              <FormControlLabel label="Enable email notifications" control={<Switch checked={data.email_enabled} disabled={busy}
                onChange={(_, checked) => preferences.mutate({ email_enabled: checked })} />} />
              <FormControlLabel label="Email me about new board chat messages" control={<Switch checked={data.email_chat_alerts}
                disabled={busy || !data.email_enabled} onChange={(_, checked) => preferences.mutate({ email_chat_alerts: checked })} />} />
            </Stack>
          </Paper>
        </Grid>
        <Grid size={{ xs: 12, md: 6 }}>
          <Paper variant="outlined" sx={{ p: { xs: 2, sm: 3 }, height: '100%' }}>
            <Stack spacing={2}>
              <Typography component="h3" variant="h6">Telegram</Typography>
              <Typography color="text.secondary">{data.telegram_linked
                ? `Telegram linked: ${data.telegram_username ? `@${data.telegram_username}` : 'private chat'}`
                : 'Not linked'}</Typography>
              {!data.telegram_bot_username && <Alert severity="info">{data.telegram_configured
                ? 'The Telegram bot is not ready.' : 'Telegram delivery is not configured on this server.'}</Alert>}
              {data.telegram_linked ? (
                <>
                  <FormControlLabel label="Notify me about new board chat messages" control={<Switch checked={data.telegram_chat_alerts}
                    disabled={busy} onChange={(_, checked) => preferences.mutate({ telegram_chat_alerts: checked })} />} />
                  <Stack direction={{ xs: 'column', sm: 'row' }} spacing={1}>
                    <Button variant="outlined" disabled={busy || !data.telegram_bot_username}
                      onClick={() => telegram.mutate('test')}>Test Notification</Button>
                    <Button color="inherit" disabled={busy} onClick={() => telegram.mutate('unlink')}>Unlink Telegram</Button>
                  </Stack>
                </>
              ) : link ? (
                <>
                  <Typography variant="body2">Open Telegram and press Start within ten minutes. This page updates when the chat is verified.</Typography>
                  <Button variant="contained" href={link} target="_blank" rel="noopener noreferrer">Open Telegram</Button>
                  <Button disabled={busy} onClick={() => telegram.mutate('link')}>Generate new link</Button>
                </>
              ) : (
                <Button variant="outlined" disabled={busy || !data.telegram_bot_username}
                  onClick={() => telegram.mutate('link')}>Link Telegram</Button>
              )}
            </Stack>
          </Paper>
        </Grid>
      </Grid>
      <Snackbar open={Boolean(notice)} message={notice} autoHideDuration={5_000} onClose={() => setNotice('')} />
    </Stack>
  );
}
