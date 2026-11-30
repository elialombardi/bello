import AddIcon from '@mui/icons-material/Add';
import DashboardOutlinedIcon from '@mui/icons-material/DashboardOutlined';
import {
  Button, Card, CardActionArea, CardContent, Chip, Grid, Paper, Stack, Typography,
} from '@mui/material';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { Link, useNavigate, useOutletContext } from 'react-router';
import { boardsApi, boardsKey, type User } from './api';
import { TitleDialog } from './dialogs';
import { NotificationSettingsPanel } from './notification-settings';
import { TrelloImportDialog } from './trello-import';
import { LoadError, Loading } from './ui';
import { roleLabels, UserRolesPanel } from './user-roles';

export function WorkspaceHome() {
  const user = useOutletContext<User>();
  const navigate = useNavigate();
  const query = useQueryClient();
  const [creating, setCreating] = useState(false);
  const [importing, setImporting] = useState(false);
  const key = boardsKey(user.id);
  const boards = useQuery({ queryKey: key, queryFn: ({ signal }) => boardsApi.list(signal) });
  const createBoard = useMutation({
    mutationFn: boardsApi.create,
    onSuccess: async (board) => {
      await query.invalidateQueries({ queryKey: key });
      void navigate(`/boards/${board.id}`);
    },
  });

  return (
    <Stack spacing={3}>
      <Stack direction={{ xs: 'column', sm: 'row' }} spacing={2} sx={{ alignItems: { sm: 'center' }, justifyContent: 'space-between' }}>
        <div>
          <Typography component="h1" variant="h4">Your boards</Typography>
          <Typography color="text.secondary">Create a board or pick up where your team left off.</Typography>
        </div>
        <Stack direction="row" spacing={1}>
          <Button variant="outlined" onClick={() => setImporting(true)}>Import Trello</Button>
          <Button variant="contained" startIcon={<AddIcon />} onClick={() => setCreating(true)}>New board</Button>
        </Stack>
      </Stack>
      {boards.isPending && <Loading label="Loading boards" />}
      {boards.isError && <LoadError error={boards.error} retry={() => void boards.refetch()} />}
      {boards.data?.length === 0 && (
        <Paper variant="outlined" sx={{ p: 4 }}>
          <Typography variant="h6">No boards yet</Typography>
          <Typography color="text.secondary">Create a board to start organizing cards and inviting teammates.</Typography>
        </Paper>
      )}
      <Grid container spacing={2}>
        {boards.data?.map((board) => (
          <Grid size={{ xs: 12, sm: 6, md: 4, lg: 3 }} key={board.id}>
            <Card variant="outlined" sx={{ height: '100%' }}>
              <CardActionArea component={Link} to={`/boards/${board.id}`} sx={{ height: '100%' }}>
                <CardContent>
                  <Stack spacing={2} sx={{ alignItems: 'flex-start' }}>
                    <DashboardOutlinedIcon color="primary" />
                    <Typography component="h2" variant="h6" sx={{ overflowWrap: 'anywhere' }}>{board.title}</Typography>
                    <Chip size="small" label={board.owner_id === user.id ? 'Owner' : 'Member'} />
                  </Stack>
                </CardContent>
              </CardActionArea>
            </Card>
          </Grid>
        ))}
      </Grid>
      {creating && <TitleDialog title="Create a board" action="Create board" onClose={() => setCreating(false)}
        onSave={(title) => createBoard.mutateAsync(title)} />}
      {importing && <TrelloImportDialog onClose={() => setImporting(false)} onImport={(board) => {
        setImporting(false);
        void query.invalidateQueries({ queryKey: key });
        void navigate(`/boards/${board.id}`);
      }} />}
    </Stack>
  );
}

export function SettingsPage() {
  const user = useOutletContext<User>();
  return (
    <Stack spacing={3}>
      <Typography component="h1" variant="h4">Settings</Typography>
      <Paper variant="outlined" sx={{ p: { xs: 2, sm: 3 } }}>
        <Stack spacing={2}>
          <Typography component="h2" variant="h6">Account</Typography>
          <Typography>Username: <strong>{user.username}</strong></Typography>
          <Typography sx={{ overflowWrap: 'anywhere' }}>Email: <strong>{user.email}</strong></Typography>
          <Typography>Role: <strong>{roleLabels[user.role]}</strong></Typography>
        </Stack>
      </Paper>
      <NotificationSettingsPanel key={user.id} userId={user.id} />
      {user.role === 'administrator' && <UserRolesPanel key={user.id} userId={user.id} />}
    </Stack>
  );
}
