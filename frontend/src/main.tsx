import { CssBaseline } from '@mui/material';
import { createTheme, ThemeProvider } from '@mui/material/styles';
import { MutationCache, QueryCache, QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { lazy, StrictMode, Suspense, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { BrowserRouter, Navigate, Route, Routes } from 'react-router';
import { ApiError, sessionKey } from './api';
import { AuthPage, ProtectedWorkspace } from './session';
import { Loading } from './ui';
import { SettingsPage, WorkspaceHome } from './workspace';

const BoardPage = lazy(() => import('./board'));

function verifySession(error: unknown) {
  if (error instanceof ApiError && error.sessionRequired && error.status === 401) {
    void queryClient.invalidateQueries({ queryKey: sessionKey });
  }
}

const queryClient = new QueryClient({
  queryCache: new QueryCache({ onError: verifySession }),
  mutationCache: new MutationCache({ onError: verifySession }),
  defaultOptions: {
    queries: {
      staleTime: 10_000,
      retry: (failures, error) => failures < 1 && (!(error instanceof ApiError) || error.status >= 500),
    },
  },
});
const themeStorageKey = 'bello.theme';
const darkTheme = createTheme({
  palette: {
    mode: 'dark',
    primary: { main: '#B6A2FF', contrastText: '#1C1333' },
    background: { default: '#10111A', paper: '#191B28' },
    text: { primary: '#F3F1FC', secondary: '#B6B7CC' },
    divider: '#35384B',
  },
  shape: { borderRadius: 10 },
  components: { MuiButton: { styleOverrides: { root: { textTransform: 'none' } } } },
});
const lightTheme = createTheme({
  palette: {
    mode: 'light',
    primary: { main: '#5D43A7', contrastText: '#FFFFFF' },
    background: { default: '#F6F5FB', paper: '#FFFFFF' },
    text: { primary: '#201B2E', secondary: '#534B66' },
    divider: '#DBD6E7',
  },
  shape: darkTheme.shape,
  components: darkTheme.components,
});

function App() {
  const [darkMode, setDarkMode] = useState(() => {
    try {
      return window.sessionStorage.getItem(themeStorageKey) !== 'light';
    } catch (error) {
      console.warn('Could not read the theme preference.', error);
      return true;
    }
  });

  function toggleTheme() {
    const next = !darkMode;
    setDarkMode(next);
    try {
      window.sessionStorage.setItem(themeStorageKey, next ? 'dark' : 'light');
    } catch (error) {
      console.warn('Could not save the theme preference.', error);
    }
  }

  return (
    <ThemeProvider theme={darkMode ? darkTheme : lightTheme}>
      <CssBaseline enableColorScheme />
      <QueryClientProvider client={queryClient}>
        <BrowserRouter>
          <Routes>
            <Route path="/login" element={<AuthPage key="login" />} />
            <Route path="/register" element={<AuthPage key="register" register />} />
            <Route element={<ProtectedWorkspace darkMode={darkMode} onToggleTheme={toggleTheme} />}>
              <Route index element={<WorkspaceHome />} />
              <Route path="/boards/:boardId" element={
                <Suspense fallback={<Loading label="Loading board" />}><BoardPage /></Suspense>
              } />
              <Route path="/settings" element={<SettingsPage />} />
            </Route>
            <Route path="*" element={<Navigate to="/" replace />} />
          </Routes>
        </BrowserRouter>
      </QueryClientProvider>
    </ThemeProvider>
  );
}

const root = document.getElementById('root');
if (!root) throw new Error('Missing application root');
createRoot(root).render(
  <StrictMode>
    <App />
  </StrictMode>,
);
