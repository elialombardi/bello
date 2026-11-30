import {
  Alert, Button, Dialog, DialogActions, DialogContent, DialogTitle, Stack, TextField, Typography,
} from '@mui/material';
import { useMutation } from '@tanstack/react-query';
import { useId, useState } from 'react';
import { errorMessage, trelloImportApi, type BoardSummary } from './api';

class ImportFileError extends Error {}

export function TrelloImportDialog({ onClose, onImport }: {
  onClose: () => void;
  onImport: (board: BoardSummary) => void;
}) {
  const titleId = useId();
  const formId = useId();
  const [mappings, setMappings] = useState(new Map<string, string>());
  const preview = useMutation({
    mutationFn: async (file: File) => {
      if (file.size >= 12 * 1024 * 1024) throw new ImportFileError('Choose a Trello JSON export smaller than 12 MiB.');
      const text = await file.text();
      let board: unknown;
      try {
        board = JSON.parse(text);
      } catch (error) {
        if (!(error instanceof SyntaxError)) throw error;
        throw new ImportFileError('This file is not valid JSON. Choose a Trello board JSON export.');
      }
      return { fileName: file.name, board, summary: await trelloImportApi.preview(board) };
    },
  });
  const submit = useMutation({
    mutationFn: (board: unknown) => trelloImportApi.import(board, Object.fromEntries(
      [...mappings].map(([id, value]) => [id, value.trim()]).filter(([, value]) => value !== ''),
    )),
    onSuccess: onImport,
  });
  const busy = preview.isPending || submit.isPending;
  const selected = preview.data;
  const failure = preview.error ?? submit.error;

  return (
    <Dialog open fullWidth maxWidth="sm" onClose={busy ? undefined : onClose} aria-labelledby={titleId}>
      <DialogTitle id={titleId}>Import Trello board</DialogTitle>
      <DialogContent>
        <Stack component="form" id={formId} spacing={2} sx={{ pt: 1 }} onSubmit={(event) => {
          event.preventDefault();
          if (!busy && selected) submit.mutate(selected.board);
        }}>
          <Typography>
            In Trello, open the board menu and use <strong>Print, export, and share → Export as JSON</strong>.
            Importing creates a new board without changing your existing boards.
          </Typography>
          <Stack direction="row" spacing={2} sx={{ alignItems: 'center' }}>
            <Button component="label" variant="outlined" disabled={busy} loading={preview.isPending} sx={{ flexShrink: 0 }}>
              Choose JSON file
              <input type="file" accept=".json,application/json" aria-label="Choose Trello JSON file" disabled={busy}
                style={{ position: 'absolute', width: 1, height: 1, clipPath: 'inset(50%)' }}
                onChange={(event) => {
                  const file = event.target.files?.[0];
                  event.target.value = '';
                  if (file) {
                    submit.reset();
                    setMappings(new Map());
                    preview.mutate(file);
                  }
                }} />
            </Button>
            {selected && <Typography variant="body2" sx={{ overflowWrap: 'anywhere' }}>{selected.fileName}</Typography>}
          </Stack>
          {failure != null && <Alert severity="error">
            {failure instanceof ImportFileError ? failure.message : errorMessage(failure)}
          </Alert>}
          {selected && (
            <>
              <Typography variant="h6" component="h2" sx={{ overflowWrap: 'anywhere' }}>{selected.summary.name}</Typography>
              <Typography variant="body2">
                {selected.summary.lists} lists, {selected.summary.cards} cards, {selected.summary.comments} comments,
                {' '}{selected.summary.attachments} attachment links
              </Typography>
              <Alert severity="info">
                Archived items are prefixed with [Archived]. Attachments stay as links and may require Trello access.
                Only comments present in the export are included, credited to their original authors.
              </Alert>
              {selected.summary.skipped_links > 0 && <Alert severity="warning">
                {selected.summary.skipped_links} invalid or unsupported attachment links will be skipped.
              </Alert>}
              {selected.summary.members.length > 0 && (
                <>
                  <Typography variant="subtitle1" component="h2">Map Trello members</Typography>
                  <Typography variant="body2" color="text.secondary">
                    Enter an existing Bello username for anyone you want to map. Mapped accounts gain access to this board.
                    Bello uses the first mapped assignee per card; cards without a match are assigned to you.
                  </Typography>
                  {selected.summary.members.map((member) => (
                    <TextField key={member.id} size="small"
                      label={`${member.username || member.fullName || member.id} → Bello username`}
                      value={mappings.get(member.id) ?? ''} disabled={busy} autoComplete="off"
                      onChange={(event) => setMappings(new Map(mappings).set(member.id, event.target.value))} />
                  ))}
                </>
              )}
            </>
          )}
        </Stack>
      </DialogContent>
      <DialogActions>
        <Button onClick={onClose} disabled={busy}>Cancel</Button>
        <Button type="submit" form={formId} variant="contained" disabled={!selected || busy} loading={submit.isPending}>
          Import board
        </Button>
      </DialogActions>
    </Dialog>
  );
}
