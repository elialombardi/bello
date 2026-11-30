import LogoutIcon from '@mui/icons-material/Logout';
import DarkModeOutlinedIcon from '@mui/icons-material/DarkModeOutlined';
import LightModeOutlinedIcon from '@mui/icons-material/LightModeOutlined';
import SettingsOutlinedIcon from '@mui/icons-material/SettingsOutlined';
import {
  Alert, AppBar, Box, Button, Card, CardContent, Container, Grid, IconButton, Stack, TextField,
  Toolbar, Tooltip, Typography,
} from '@mui/material';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useState, type FormEvent } from 'react';
import { Link, Navigate, Outlet, useLocation } from 'react-router';
import { authApi, errorMessage, sessionKey, type User } from './api';
import { NavbarNotifications } from './notifications';
import { LoadError, Loading } from './ui';

function WorkspaceMark({ size }: { size: number }) {
  return <Box component="img" src={`${import.meta.env.BASE_URL}favicon.svg`} alt="" width={size} height={size} />;
}

function useSession() {
  return useQuery({ queryKey: sessionKey, queryFn: ({ signal }) => authApi.me(signal), staleTime: 30_000 });
}

type ThemeToggleProps = { darkMode: boolean; onToggleTheme: () => void };

export function ProtectedWorkspace(props: ThemeToggleProps) {
  const session = useSession();
  const location = useLocation();
  if (session.isPending) return <Loading label="Checking your session" />;
  if (session.isError && session.data === undefined) {
    return <Container maxWidth="sm"><LoadError error={session.error} retry={() => void session.refetch()} /></Container>;
  }
  if (!session.data) {
    return <Navigate to="/login" replace state={{ from: location.pathname }} />;
  }
  return <WorkspaceLayout user={session.data} {...props} />;
}

function WorkspaceLayout({ user, darkMode, onToggleTheme }: { user: User } & ThemeToggleProps) {
  const query = useQueryClient();
  const themeAction = darkMode ? 'Switch to light theme' : 'Switch to dark theme';
  const signOut = useMutation({
    mutationFn: authApi.logout,
    onSuccess: async () => {
      await query.cancelQueries({ queryKey: sessionKey });
      query.removeQueries({ queryKey: ['workspace'] });
      query.setQueryData(sessionKey, null);
    },
  });

  return (
    <>
      <AppBar position="static" color="transparent" elevation={0}
        sx={{ bgcolor: 'background.paper', borderBottom: 1, borderColor: 'divider' }}>
        <Toolbar sx={{ gap: { xs: 1, sm: 2 } }}>
          <Button component={Link} to="/" color="inherit" startIcon={<WorkspaceMark size={24} />}
            sx={{ typography: 'subtitle1', textTransform: 'none', whiteSpace: 'nowrap' }}>
            Bello
          </Button>
          <Box sx={{ flex: 1 }} />
          <Typography variant="body2" sx={{ display: { xs: 'none', sm: 'block' } }}>{user.username}</Typography>
          <NavbarNotifications key={user.id} userId={user.id} />
          <Tooltip title={themeAction}>
            <IconButton color="inherit" aria-label={themeAction} onClick={onToggleTheme}>
              {darkMode ? <LightModeOutlinedIcon /> : <DarkModeOutlinedIcon />}
            </IconButton>
          </Tooltip>
          <Tooltip title="Settings">
            <IconButton component={Link} to="/settings" color="inherit" aria-label="Settings">
              <SettingsOutlinedIcon />
            </IconButton>
          </Tooltip>
          <Tooltip title="Sign out">
            <IconButton color="inherit" aria-label="Sign out" loading={signOut.isPending} onClick={() => signOut.mutate()}>
              <LogoutIcon />
            </IconButton>
          </Tooltip>
        </Toolbar>
      </AppBar>
      <Container component="main" maxWidth={false} sx={{ py: { xs: 2, sm: 4 }, maxWidth: 1600 }}>
        {signOut.isError && <LoadError error={signOut.error} retry={() => signOut.mutate()} />}
        <Outlet context={user} />
      </Container>
    </>
  );
}

export function AuthPage({ register = false }: { register?: boolean }) {
  const session = useSession();
  const query = useQueryClient();
  const location = useLocation();
  const [email, setEmail] = useState('');
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [validation, setValidation] = useState('');
  const signIn = useMutation({
    mutationFn: () => register ? authApi.register(username, email, password) : authApi.login(email, password),
    onSuccess: async (user) => {
      await query.cancelQueries({ queryKey: sessionKey });
      query.removeQueries({ queryKey: ['workspace'] });
      query.setQueryData(sessionKey, user);
    },
  });
  const from = location.state?.from;
  const redirect = typeof from === 'string' && /^\/(?:boards\/[a-f0-9-]+|settings)?$/i.test(from) ? from : '/';
  if (session.data) return <Navigate to={redirect} replace />;
  if (session.isPending) return <Loading label="Checking your session" />;

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (signIn.isPending) return;
    const length = new TextEncoder().encode(password).length;
    if (length > 72 || (register && length < 8)) {
      signIn.reset();
      setValidation('Password must contain 8 to 72 bytes.');
      return;
    }
    setValidation('');
    signIn.mutate();
  }

  return (
    <Container component="main" maxWidth="md">
      <Grid container sx={{ justifyContent: 'center', pt: { xs: 4, sm: 10 } }}>
        <Grid size={{ xs: 12, sm: 8, md: 6 }}>
          <Card>
            <CardContent sx={{ p: { xs: 3, sm: 4 } }}>
              <Stack component="form" onSubmit={submit} spacing={2.5}>
                <Stack spacing={1} sx={{ alignItems: 'center', textAlign: 'center' }}>
                  <WorkspaceMark size={40} />
                  <Typography component="h1" variant="h4">{register ? 'Create an account' : 'Sign in'}</Typography>
                  <Typography color="text.secondary">Organize work together in Bello.</Typography>
                </Stack>
                {session.isError && <LoadError error={session.error} retry={() => void session.refetch()} />}
                {(validation || signIn.isError) && <Alert severity="error">{validation || errorMessage(signIn.error)}</Alert>}
                {register && <TextField required label="Username" autoComplete="username" value={username}
                  onChange={(event) => setUsername(event.target.value)} helperText="3–32 letters, digits, underscores, or hyphens" />}
                <TextField required type="email" label="Email" autoComplete={register ? 'email' : 'username'} value={email}
                  onChange={(event) => setEmail(event.target.value)} />
                <TextField required type="password" label="Password" autoComplete={register ? 'new-password' : 'current-password'}
                  value={password} onChange={(event) => setPassword(event.target.value)} />
                <Button type="submit" variant="contained" loading={signIn.isPending}>
                  {register ? 'Create account' : 'Sign in'}
                </Button>
                <Button component={Link} to={register ? '/login' : '/register'} state={location.state}>
                  {register ? 'Already have an account? Sign in' : 'Create an account'}
                </Button>
              </Stack>
            </CardContent>
          </Card>
        </Grid>
      </Grid>
    </Container>
  );
}
