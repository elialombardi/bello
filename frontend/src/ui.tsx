import {
  Alert, Avatar, Box, Button, CircularProgress, Stack, Tooltip, Typography,
} from '@mui/material';
import type { Member } from './api';
import { errorMessage } from './api';

export function MemberAvatar({ member }: { member: Member }) {
  return (
    <Tooltip title={member.username}>
      <Avatar
        aria-label={`Assigned to ${member.username}`}
        sx={{ width: 28, height: 28, fontSize: '0.8rem', bgcolor: 'primary.light', color: 'primary.contrastText' }}
      >
        {member.username.slice(0, 2).toUpperCase()}
      </Avatar>
    </Tooltip>
  );
}

export function Loading({ label }: { label: string }) {
  return (
    <Stack role="status" direction="row" spacing={2} sx={{ justifyContent: 'center', alignItems: 'center', py: 7 }}>
      <CircularProgress size={22} aria-label={label} />
      <Typography color="text.secondary">{label}</Typography>
    </Stack>
  );
}

export function LoadError({ error, retry }: { error: unknown; retry?: () => void }) {
  return (
    <Box sx={{ my: 2 }}>
      <Alert
        severity="error"
        action={retry && <Button color="inherit" onClick={retry}>Retry</Button>}
      >
        {errorMessage(error)}
      </Alert>
    </Box>
  );
}
