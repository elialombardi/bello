import {
  Alert, Autocomplete, Box, Button, Dialog, DialogActions, DialogContent, DialogContentText,
  DialogTitle, Link, MenuItem, Stack, TextField, Typography,
} from '@mui/material';
import { useQuery } from '@tanstack/react-query';
import { useEffect, useId, useState, type FormEvent, type ReactNode } from 'react';
import { boardsApi, errorMessage, type BoardList, type Card, type CardFields, type Member } from './api';
import { CardComments } from './card-comments';
import { MemberAvatar } from './ui';

function FormDialog({
  title, action, onClose, onSubmit, children, extraContent, destructive = false, submitDisabled = false,
}: {
  title: string;
  action: string;
  onClose: () => void;
  onSubmit: () => Promise<unknown>;
  children: ReactNode;
  extraContent?: ReactNode;
  destructive?: boolean;
  submitDisabled?: boolean;
}) {
  const titleId = useId();
  const formId = useId();
  const [error, setError] = useState('');
  const [pending, setPending] = useState(false);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending || submitDisabled) return;
    setError('');
    setPending(true);
    try {
      await onSubmit();
      onClose();
    } catch (error) {
      setError(error instanceof InputError ? error.message : errorMessage(error));
      setPending(false);
    }
  }

  return (
    <Dialog open onClose={pending ? undefined : onClose} fullWidth maxWidth={extraContent ? 'lg' : 'sm'} aria-labelledby={titleId}>
      <DialogTitle id={titleId}>{title}</DialogTitle>
      <DialogContent sx={extraContent ? {
        display: 'grid',
        gridTemplateColumns: { xs: 'minmax(0, 1fr)', md: 'minmax(0, 2fr) minmax(0, 3fr)' },
        gridTemplateRows: { md: 'minmax(0, 1fr)' },
        gap: { xs: 3, md: 0 },
        p: { md: 0 },
        overflow: { md: 'hidden' },
      } : undefined}>
        <Stack component="form" id={formId} onSubmit={submit} spacing={2}
          sx={extraContent ? { pt: 1, px: { md: 3 }, pb: { md: 2 }, overflowY: { md: 'auto' } } : { pt: 1 }}>
          {error && <Alert severity="error">{error}</Alert>}
          {children}
        </Stack>
        {extraContent && (
          <Box sx={{
            borderTop: { xs: 1, md: 0 }, borderLeft: { md: 1 }, borderColor: 'divider',
            pt: { xs: 2, md: 1 }, px: { md: 3 }, pb: { md: 2 }, overflowY: { md: 'auto' },
          }}>
            {extraContent}
          </Box>
        )}
      </DialogContent>
      <DialogActions sx={{ px: 3, pb: 2 }}>
        <Button disabled={pending} onClick={onClose}>Cancel</Button>
        <Button type="submit" form={formId} variant="contained" color={destructive ? 'error' : 'primary'}
          loading={pending} disabled={submitDisabled}>
          {action}
        </Button>
      </DialogActions>
    </Dialog>
  );
}

export function TitleDialog({ title, action, initialValue = '', onClose, onSave }: {
  title: string;
  action: string;
  initialValue?: string;
  onClose: () => void;
  onSave: (value: string) => Promise<unknown>;
}) {
  const [value, setValue] = useState(initialValue);
  return (
    <FormDialog title={title} action={action} onClose={onClose} onSubmit={() => onSave(value.trim())}>
      <TextField autoFocus required label="Title" value={value} onChange={(event) => setValue(event.target.value)}
        slotProps={{ htmlInput: { maxLength: 120 } }} />
    </FormDialog>
  );
}

export function InviteDialog({ boardId, userId, members, onClose, onInvite }: {
  boardId: string;
  userId: string;
  members: Member[];
  onClose: () => void;
  onInvite: (username: string) => Promise<unknown>;
}) {
  const [selected, setSelected] = useState<Member | null>(null);
  const [input, setInput] = useState('');
  const [query, setQuery] = useState('');
  const prefix = input.trim().toLowerCase();
  const canSearch = !selected && prefix.length >= 2 && prefix.length <= 32;
  const ready = canSearch && query === prefix;
  useEffect(() => {
    if (!canSearch) return;
    const timer = window.setTimeout(() => setQuery(prefix), 250);
    return () => window.clearTimeout(timer);
  }, [canSearch, prefix]);
  const candidates = useQuery({
    queryKey: ['workspace', userId, 'invite-candidates', boardId, query],
    queryFn: ({ signal }) => boardsApi.inviteCandidates(boardId, query, signal),
    enabled: ready,
  });
  const options = ready ? candidates.data?.filter((candidate) => !members.some((member) => member.id === candidate.id)) ?? [] : [];
  const searchError = ready && candidates.isError;
  const loading = canSearch && (!ready || candidates.isFetching);
  return (
    <FormDialog title="Invite a board member" action="Invite" onClose={onClose} submitDisabled={!selected}
      onSubmit={async () => { if (selected) await onInvite(selected.username); }}>
      <Autocomplete
        clearOnBlur={false}
        value={selected}
        inputValue={input}
        onChange={(_, user) => setSelected(user)}
        onInputChange={(_, value, reason) => {
          setInput(value);
          if (reason === 'input') setSelected(null);
        }}
        options={selected ? [selected] : options}
        filterOptions={(results) => results}
        getOptionLabel={(user) => user.username}
        isOptionEqualToValue={(option, value) => option.id === value.id}
        loading={loading}
        loadingText="Searching users..."
        noOptionsText={searchError ? 'Search unavailable' : canSearch ? 'No matching users' : 'Type 2 to 32 characters'}
        renderInput={(params) => <TextField {...params} autoFocus label="Username" error={searchError}
          helperText={searchError ? errorMessage(candidates.error) : 'Search by username, then select a user to invite.'} />}
      />
    </FormDialog>
  );
}

export function DeleteDialog({ title, detail, onClose, onDelete }: {
  title: string;
  detail: string;
  onClose: () => void;
  onDelete: () => Promise<unknown>;
}) {
  return (
    <FormDialog title={title} action="Delete" destructive onClose={onClose} onSubmit={onDelete}>
      <DialogContentText>{detail}</DialogContentText>
    </FormDialog>
  );
}

function localDateTime(iso: string | null | undefined) {
  if (!iso) return '';
  const date = new Date(iso);
  return new Date(date.getTime() - date.getTimezoneOffset() * 60_000).toISOString().slice(0, 16);
}

export function CardDialog({ edit, list, lists, members, onClose, onSave }: {
  edit?: { card: Card; boardId: string; userId: string; focusComments?: boolean };
  list: BoardList;
  lists: BoardList[];
  members: Member[];
  onClose: () => void;
  onSave: (fields: CardFields, listId: string) => Promise<unknown>;
}) {
  const card = edit?.card;
  const [title, setTitle] = useState(card?.title ?? '');
  const [description, setDescription] = useState(card?.description ?? '');
  const [assigneeId, setAssigneeId] = useState(card?.assignee_id ?? '');
  const [assigneeError, setAssigneeError] = useState(false);
  const initialDueDate = localDateTime(card?.due_date);
  const [dueDate, setDueDate] = useState(initialDueDate);
  const [listId, setListId] = useState(list.id);
  const assignee = members.find(({ id }) => id === assigneeId) ?? null;

  async function save() {
    if (!assignee) {
      setAssigneeError(true);
      throw new InputError('Select one board member before saving.');
    }
    const deadline = dueDate === initialDueDate ? card?.due_date ?? null : dueDate ? new Date(dueDate).toISOString() : null;
    await onSave({ title: title.trim(), description, assignee_id: assignee.id, due_date: deadline }, listId);
  }

  return (
    <FormDialog title={card ? 'Edit card' : 'Create card'} action={card ? 'Save changes' : 'Create card'}
      onClose={onClose} onSubmit={save} extraContent={edit && (
        <CardComments boardId={edit.boardId} cardId={edit.card.id} members={members} userId={edit.userId}
          autoFocus={edit.focusComments} />
      )}>
      <TextField autoFocus={!edit?.focusComments} required label="Title" value={title} onChange={(event) => setTitle(event.target.value)}
        slotProps={{ htmlInput: { maxLength: 120 } }} />
      <TextField multiline minRows={3} label="Description" value={description} onChange={(event) => setDescription(event.target.value)}
        slotProps={{ htmlInput: { maxLength: 10000 } }} />
      <Autocomplete
        options={members}
        value={assignee}
        getOptionLabel={(person) => person.username}
        isOptionEqualToValue={(option, person) => option.id === person.id}
        onChange={(_, person) => {
          setAssigneeId(person?.id ?? '');
          setAssigneeError(!person);
        }}
        renderOption={(props, person) => {
          const { key, ...optionProps } = props;
          return <Box component="li" key={key} {...optionProps} sx={{ gap: 1 }}><MemberAvatar member={person} />{person.username}</Box>;
        }}
        renderInput={(params) =>
          <TextField {...params} required label="Assignee" error={assigneeError}
            helperText={assigneeError ? 'Select one board member.' : 'Every card needs one responsible member.'} />}
      />
      <TextField type="datetime-local" label="Due date" value={dueDate} onChange={(event) => setDueDate(event.target.value)}
        slotProps={{ inputLabel: { shrink: true } }} />
      {card && <TextField select label="List" value={listId} onChange={(event) => setListId(event.target.value)}>
        {lists.map((option) => <MenuItem value={option.id} key={option.id}>{option.title}</MenuItem>)}
      </TextField>}
      {!!card?.attachment_links?.length && (
        <Stack spacing={1}>
          <Typography variant="subtitle2" component="h2">Imported attachment links</Typography>
          {card.attachment_links.map(({ name, url }, index) => (
            <Link key={index} href={url} target="_blank" rel="noopener noreferrer" sx={{ overflowWrap: 'anywhere' }}>{name}</Link>
          ))}
        </Stack>
      )}
    </FormDialog>
  );
}

class InputError extends Error {}
