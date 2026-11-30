import AttachFileIcon from '@mui/icons-material/AttachFile';
import CloseIcon from '@mui/icons-material/Close';
import {
  Alert, Box, Button, IconButton, List, ListItem, MenuItem,
  Paper, Stack, TextField, Tooltip, Typography,
} from '@mui/material';
import { useInfiniteQuery, useMutation, useQueryClient } from '@tanstack/react-query';
import { lazy, Suspense, useEffect, useId, useRef, useState, type ClipboardEvent, type FormEvent } from 'react';
import { commentsApi, errorMessage, type CardComment, type Member } from './api';
import { LoadError, Loading, MemberAvatar } from './ui';

const maxFiles = 3;
const maxImageSize = 4 * 1024 * 1024;
const maxCommentLength = 4000;
const dateFormat = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' });
const CommentMarkdown = lazy(() => import('./comment-markdown'));
const codeLanguages = [
  ['plaintext', 'Plain text'],
  ['bash', 'Bash / Shell'],
  ['c', 'C'],
  ['cpp', 'C++'],
  ['csharp', 'C#'],
  ['css', 'CSS'],
  ['diff', 'Diff'],
  ['go', 'Go'],
  ['xml', 'HTML / XML'],
  ['java', 'Java'],
  ['javascript', 'JavaScript'],
  ['json', 'JSON'],
  ['kotlin', 'Kotlin'],
  ['markdown', 'Markdown'],
  ['php', 'PHP'],
  ['python', 'Python'],
  ['ruby', 'Ruby'],
  ['rust', 'Rust'],
  ['sql', 'SQL'],
  ['typescript', 'TypeScript'],
  ['yaml', 'YAML'],
] as const;

export function CardComments({ boardId, cardId, members, userId, autoFocus }: {
  boardId: string; cardId: string; members: Member[]; userId: string; autoFocus?: boolean;
}) {
  const titleId = useId();
  const client = useQueryClient();
  const [body, setBody] = useState('');
  const [files, setFiles] = useState<File[]>([]);
  const [attachmentError, setAttachmentError] = useState('');
  const key = ['workspace', userId, 'card-comments', boardId, cardId] as const;
  const thread = useInfiniteQuery({
    queryKey: key,
    initialPageParam: null as string | null,
    queryFn: ({ pageParam, signal }) => commentsApi.list(boardId, cardId, pageParam, signal),
    getNextPageParam: (last) => last.before,
  });
  const post = useMutation({
    mutationFn: () => commentsApi.create(boardId, cardId, body.trim(), files),
    onSuccess: async () => {
      setBody('');
      setFiles([]);
      setAttachmentError('');
      await client.invalidateQueries({ queryKey: key });
    },
  });

  const imagesEnabled = Boolean(thread.data?.pages[0]?.images_enabled);
  const comments = thread.data?.pages.flatMap((page) => page.comments) ?? [];

  async function saveComment(commentId: string, value: string) {
    const updated = await commentsApi.edit(boardId, cardId, commentId, value);
    client.setQueryData<NonNullable<typeof thread.data>>(key, (data) => data && ({
      ...data,
      pages: data.pages.map((page) => ({
        ...page,
        comments: page.comments.map((comment) => comment.id === updated.id ? updated : comment),
      })),
    }));
    void client.invalidateQueries({ queryKey: key });
  }

  function addFiles(incoming: File[]) {
    if (!imagesEnabled || post.isPending) return;
    const next = [...files];
    let error = '';
    for (const file of incoming) {
      if (!/^image\/(?:png|jpeg|gif)$/.test(file.type) && (file.type || !/\.(?:png|jpe?g|gif)$/i.test(file.name))) {
        error = 'Attach PNG, JPEG or GIF images only.';
      } else if (file.size === 0 || file.size > maxImageSize) {
        error = 'Images must be nonempty and no larger than 4 MiB.';
      } else if (next.length >= maxFiles) {
        error = 'You can attach up to 3 images per comment.';
      } else {
        next.push(file);
      }
    }
    setFiles(next);
    setAttachmentError(error);
  }

  function paste(event: ClipboardEvent) {
    const images = Array.from(event.clipboardData.files).filter((file) => file.type.startsWith('image/'));
    if (!images.length) return;
    if (!event.clipboardData.getData('text/plain')) event.preventDefault();
    if (!imagesEnabled) {
      setAttachmentError('Image attachments are not configured on this server.');
      return;
    }
    addFiles(images);
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (post.isPending || (!body.trim() && !files.length)) return;
    post.mutate();
  }

  return (
    <Stack component="section" aria-labelledby={titleId} spacing={2}>
      <Typography id={titleId} component="h2" variant="h6">Comments</Typography>
      <Stack component="form" onSubmit={submit} spacing={1.5}>
        <CommentBodyField label="Write a comment" body={body} onChange={setBody} members={members}
          autoFocus={autoFocus} disabled={post.isPending} onPaste={paste} imagesEnabled={imagesEnabled} />
        {files.length > 0 && (
          <Stack direction="row" useFlexGap sx={{ gap: 1, flexWrap: 'wrap' }}>
            {files.map((file, index) => (
              <PendingImage key={`${file.name}-${index}`} file={file} disabled={post.isPending}
                onRemove={() => { setFiles(files.filter((_, i) => i !== index)); setAttachmentError(''); }} />
            ))}
          </Stack>
        )}
        {attachmentError && <Alert severity="warning">{attachmentError}</Alert>}
        {post.isError && <Alert severity="error">{errorMessage(post.error)}</Alert>}
        <Stack direction="row" useFlexGap sx={{ flexWrap: 'wrap', gap: 1, justifyContent: 'space-between' }}>
          {imagesEnabled ? (
            <Button component="label" startIcon={<AttachFileIcon />} disabled={post.isPending}>
              Upload images
              <Box component="input" type="file" accept="image/png,image/jpeg,image/gif" multiple
                aria-label="Upload comment images" disabled={post.isPending}
                sx={{ position: 'absolute', width: 1, height: 1, overflow: 'hidden', clipPath: 'inset(50%)' }}
                onChange={(event) => {
                  addFiles(Array.from(event.target.files ?? []));
                  event.target.value = '';
                }} />
            </Button>
          ) : <Box />}
          <Button type="submit" variant="contained" loading={post.isPending} disabled={!body.trim() && !files.length}>Post comment</Button>
        </Stack>
      </Stack>
      {thread.isPending && <Loading label="Loading comments" />}
      {thread.isError && <LoadError error={thread.error} retry={() => void thread.refetch()} />}
      {thread.isSuccess && comments.length === 0 && <Typography color="text.secondary">No comments yet.</Typography>}
      {comments.length > 0 && (
        <Suspense fallback={<Loading label="Loading formatted comments" />}>
          <List aria-label="Card comments" disablePadding sx={{ display: 'grid', gridTemplateColumns: 'minmax(0, 1fr)', gap: 1 }}>
            {comments.map((comment) => <CommentItem key={comment.id} boardId={boardId} cardId={cardId} comment={comment}
              members={members} onSave={comment.author.id === userId ? (value) => saveComment(comment.id, value) : undefined} />)}
          </List>
        </Suspense>
      )}
      {thread.hasNextPage && <Button onClick={() => void thread.fetchNextPage()} loading={thread.isFetchingNextPage}>Load older comments</Button>}
    </Stack>
  );
}

function CommentBodyField({ label, body, onChange, members, disabled, autoFocus, onPaste, imagesEnabled }: {
  label: string;
  body: string;
  onChange: (body: string) => void;
  members: Member[];
  disabled: boolean;
  autoFocus?: boolean;
  onPaste?: (event: ClipboardEvent) => void;
  imagesEnabled?: boolean;
}) {
  const inputRef = useRef<HTMLTextAreaElement>(null);
  const [caret, setCaret] = useState(0);
  const [language, setLanguage] = useState('plaintext');
  const [formatError, setFormatError] = useState('');
  const mention = body.slice(0, caret).match(/(?:^|[^a-z0-9_.+@-])@([a-z0-9_-]{0,32})$/i);
  const people = mention ? members.filter(({ username }) =>
    username.startsWith(mention[1].toLowerCase())).slice(0, 6) : [];

  function focusSelection(start: number, end = start) {
    setCaret(end);
    requestAnimationFrame(() => {
      inputRef.current?.focus();
      inputRef.current?.setSelectionRange(start, end);
    });
  }

  function insertCodeBlock() {
    const input = inputRef.current;
    if (!input) return;
    const before = body.slice(0, input.selectionStart);
    const selected = body.slice(input.selectionStart, input.selectionEnd);
    const after = body.slice(input.selectionEnd);
    const fence = '`'.repeat(Math.max(3, ...[...selected.matchAll(/`+/g)].map(([run]) => run.length + 1)));
    const opening = `${before}${before && !before.endsWith('\n') ? '\n' : ''}${fence}${language}\n`;
    const next = `${opening}${selected}${selected.endsWith('\n') ? '' : '\n'}${fence}${after && !after.startsWith('\n') ? '\n' : ''}${after}`;
    if (next.length > maxCommentLength) {
      setFormatError('The code block would exceed the 4000-character comment limit.');
      return;
    }
    setFormatError('');
    onChange(next);
    focusSelection(opening.length, opening.length + selected.length);
  }

  function selectMention(username: string) {
    if (!mention) return;
    const start = caret - mention[1].length - 1;
    const tail = body.slice(caret).replace(/^[a-z0-9_-]+/i, '');
    const leading = `${body.slice(0, start)}@${username}`;
    const separator = !tail || /^[a-z0-9@]/i.test(tail) ? ' ' : '';
    onChange(`${leading}${separator}${tail}`);
    focusSelection(leading.length + separator.length);
  }

  return (
    <Stack spacing={1.5}>
      <TextField autoFocus={autoFocus} multiline minRows={2} maxRows={6} label={label} value={body}
        inputRef={inputRef} onPaste={onPaste} disabled={disabled}
        onChange={(event) => {
          onChange(event.target.value);
          setFormatError('');
          setCaret(event.target.selectionStart ?? 0);
        }}
        onSelect={() => setCaret(inputRef.current?.selectionStart ?? 0)}
        slotProps={{ htmlInput: { maxLength: maxCommentLength } }}
        helperText={imagesEnabled ? 'Markdown supported. Type @ to mention a board member, or paste a screenshot.'
          : 'Markdown supported. Type @ to mention a board member.'} />
      <Stack direction="row" useFlexGap sx={{ gap: 1, flexWrap: 'wrap' }}>
        <TextField select size="small" label="Code language" value={language} disabled={disabled}
          onChange={(event) => setLanguage(event.target.value)} sx={{ minWidth: 160 }}>
          {codeLanguages.map(([id, label]) => <MenuItem key={id} value={id}>{label}</MenuItem>)}
        </TextField>
        <Button type="button" onClick={insertCodeBlock} disabled={disabled}>Insert code block</Button>
      </Stack>
      {body && formatError && <Alert severity="warning">{formatError}</Alert>}
      {people.length > 0 && !disabled && (
        <Stack direction="row" useFlexGap sx={{ gap: 0.5, flexWrap: 'wrap' }} role="group" aria-label="Mention suggestions">
          {people.map(({ id, username }) => (
            <Button key={id} size="small" variant="outlined" onClick={() => selectMention(username)}>@{username}</Button>
          ))}
        </Stack>
      )}
    </Stack>
  );
}

function PendingImage({ file, disabled, onRemove }: { file: File; disabled: boolean; onRemove: () => void }) {
  const [url, setURL] = useState('');
  useEffect(() => {
    const next = URL.createObjectURL(file);
    setURL(next);
    return () => URL.revokeObjectURL(next);
  }, [file]);
  return (
    <Stack direction="row" spacing={0.5} sx={{ alignItems: 'center', maxWidth: '100%' }}>
      {url && <Box component="img" src={url} alt="" sx={{ width: 40, height: 40, objectFit: 'cover', borderRadius: 1 }} />}
      <Typography variant="caption" noWrap>{file.name}</Typography>
      <Tooltip title="Remove image"><IconButton size="small" aria-label={`Remove ${file.name}`} onClick={onRemove} disabled={disabled}>
        <CloseIcon fontSize="small" />
      </IconButton></Tooltip>
    </Stack>
  );
}

function EditCommentForm({ comment, members, onSave, onClose }: {
  comment: CardComment; members: Member[]; onSave: (body: string) => Promise<void>; onClose: () => void;
}) {
  const [body, setBody] = useState(comment.body);
  const save = useMutation({ mutationFn: onSave, onSuccess: onClose });
  const value = body.trim();
  const canSave = value !== comment.body && (value !== '' || comment.images.length > 0);
  return (
    <Stack component="form" spacing={1} onSubmit={(event) => {
      event.preventDefault();
      if (canSave && !save.isPending) save.mutate(value);
    }}>
      <CommentBodyField label="Edit comment text" body={body} onChange={setBody} members={members}
        autoFocus disabled={save.isPending} />
      {save.isError && <Alert severity="error">{errorMessage(save.error)}</Alert>}
      <Stack direction="row" spacing={1} sx={{ justifyContent: 'flex-end' }}>
        <Button type="button" disabled={save.isPending} onClick={onClose}>Cancel edit</Button>
        <Button type="submit" variant="contained" loading={save.isPending} disabled={!canSave}>Save comment</Button>
      </Stack>
    </Stack>
  );
}

function CommentItem({ boardId, cardId, comment, members, onSave }: {
  boardId: string; cardId: string; comment: CardComment; members: Member[]; onSave?: (body: string) => Promise<void>;
}) {
  const [editing, setEditing] = useState(false);
  return (
    <ListItem disablePadding>
      <Paper variant="outlined" sx={{ p: 1.5, width: '100%', minWidth: 0 }}>
        <Stack spacing={1}>
          <Stack direction="row" useFlexGap sx={{ alignItems: 'center', flexWrap: 'wrap', gap: 1 }}>
            <MemberAvatar member={comment.author} />
            <Typography variant="subtitle2" sx={{ overflowWrap: 'anywhere' }}>
              {comment.imported_author ? `${comment.imported_author} (Trello, imported by ${comment.author.username})` : comment.author.username}
            </Typography>
            <Typography variant="caption" component="time" dateTime={comment.created_at} color="text.secondary">
              {dateFormat.format(new Date(comment.created_at))}
            </Typography>
            {comment.edited_at && <Typography variant="caption" color="text.secondary">Edited</Typography>}
            {onSave && !editing && <Button size="small" onClick={() => setEditing(true)} sx={{ ml: 'auto' }}>Edit comment</Button>}
          </Stack>
          {onSave && editing ? (
            <EditCommentForm comment={comment} members={members} onSave={onSave} onClose={() => setEditing(false)} />
          ) : comment.body && <CommentMarkdown body={comment.body} mentions={comment.mentions} />}
          {comment.images.length > 0 && (
            <Stack direction="row" useFlexGap sx={{ flexWrap: 'wrap', gap: 1 }}>
              {comment.images.map(({ id, filename }) => {
                const url = commentsApi.imageURL(boardId, cardId, comment.id, id);
                return <Box component="a" key={id} href={url} target="_blank" rel="noopener noreferrer"
                  aria-label={`Open ${filename}`} sx={{ display: 'block', maxWidth: '100%' }}>
                  <Box component="img" src={url} alt={filename} loading="lazy"
                    sx={{ display: 'block', maxWidth: '100%', maxHeight: 180, borderRadius: 1 }} />
                </Box>;
              })}
            </Stack>
          )}
        </Stack>
      </Paper>
    </ListItem>
  );
}

