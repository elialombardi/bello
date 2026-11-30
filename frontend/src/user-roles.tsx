import { Alert, Button, MenuItem, Paper, Stack, TextField, Typography } from '@mui/material';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { ApiError, errorMessage, rolesApi, sessionKey, type RoleAccount, type UserRole } from './api';

export const roleLabels: Record<UserRole, string> = { user: 'User', administrator: 'Administrator' };

export function UserRolesPanel({ userId }: { userId: string }) {
  const query = useQueryClient();
  const [username, setUsername] = useState('');
  const [account, setAccount] = useState<RoleAccount>();
  const [role, setRole] = useState<UserRole>('user');
  const refreshRoleOnForbidden = (error: unknown) => {
    if (error instanceof ApiError && error.status === 403) {
      void query.invalidateQueries({ queryKey: sessionKey });
    }
  };
  const find = useMutation({
    mutationFn: rolesApi.find,
    onSuccess: (found) => {
      setAccount(found);
      setRole(found.role);
    },
    onError: refreshRoleOnForbidden,
  });
  const save = useMutation({
    mutationFn: (change: { username: string; role: UserRole }) => rolesApi.update(change.username, change.role),
    onSuccess: setAccount,
    onError: refreshRoleOnForbidden,
  });
  const busy = find.isPending || save.isPending;
  const error = find.isError ? find.error : save.error;

  return (
    <Paper variant="outlined" sx={{ p: { xs: 2, sm: 3 } }}>
      <Stack spacing={2}>
        <Typography component="h2" variant="h6">User roles</Typography>
        <Typography color="text.secondary">Look up an account by username to change its role. This does not change board access.</Typography>
        <Stack component="form" direction={{ xs: 'column', sm: 'row' }} spacing={2}
          onSubmit={(event) => {
            event.preventDefault();
            if (busy || !username.trim()) return;
            setAccount(undefined);
            save.reset();
            find.mutate(username.trim());
          }}>
          <TextField required label="Username to look up" value={username} disabled={busy}
            onChange={(event) => {
              setUsername(event.target.value);
              setAccount(undefined);
              find.reset();
              save.reset();
            }} />
          <Button type="submit" variant="outlined" loading={find.isPending} disabled={busy || !username.trim()}>
            Find account
          </Button>
        </Stack>
        {(find.isError || save.isError) && <Alert severity="error">{errorMessage(error)}</Alert>}
        {account && (
          <Stack spacing={2} sx={{ alignItems: 'flex-start' }}>
            <Typography><strong>{account.username}</strong>: {roleLabels[account.role]}</Typography>
            {account.id === userId ? (
              <Typography color="text.secondary">You cannot change your own role.</Typography>
            ) : (
              <Stack direction={{ xs: 'column', sm: 'row' }} spacing={2}>
                <TextField select label="New role" value={role} disabled={busy} sx={{ minWidth: 180 }}
                  onChange={(event) => {
                    if (event.target.value === 'user' || event.target.value === 'administrator') {
                      setRole(event.target.value);
                      save.reset();
                    }
                  }}>
                  <MenuItem value="user">{roleLabels.user}</MenuItem>
                  <MenuItem value="administrator">{roleLabels.administrator}</MenuItem>
                </TextField>
                <Button variant="contained" loading={save.isPending} disabled={busy || role === account.role}
                  onClick={() => save.mutate({ username: account.username, role })}>
                  Save role
                </Button>
              </Stack>
            )}
            {save.isSuccess && <Alert severity="success">Role updated.</Alert>}
          </Stack>
        )}
      </Stack>
    </Paper>
  );
}
