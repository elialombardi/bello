import AddIcon from '@mui/icons-material/Add';
import ArrowBackIcon from '@mui/icons-material/ArrowBack';
import CommentOutlinedIcon from '@mui/icons-material/CommentOutlined';
import DeleteOutlinedIcon from '@mui/icons-material/DeleteOutlined';
import EditOutlinedIcon from '@mui/icons-material/EditOutlined';
import GroupOutlinedIcon from '@mui/icons-material/GroupOutlined';
import PersonAddAltOutlinedIcon from '@mui/icons-material/PersonAddAltOutlined';
import {
  Alert, Badge, Box, Button, Card as MuiCard, CardActionArea, CardContent, FormControlLabel,
  IconButton, Paper, Snackbar, Stack, Switch, Tooltip, Typography,
} from '@mui/material';
import { styled } from '@mui/material/styles';
import { PointerActivationConstraints } from '@dnd-kit/dom';
import { isSortable } from '@dnd-kit/dom/sortable';
import { DragDropProvider, KeyboardSensor, PointerSensor, useDroppable, type DragEndEvent, type DragOverEvent } from '@dnd-kit/react';
import { useSortable } from '@dnd-kit/react/sortable';
import { move } from '@dnd-kit/helpers';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { Link, useNavigate, useOutletContext, useParams, useSearchParams } from 'react-router';
import {
  ApiError, boardKey, boardsApi, boardsKey, errorMessage,
  type Board, type BoardList, type Card, type Member, type User,
} from './api';
import { CardDialog, DeleteDialog, InviteDialog, TitleDialog } from './dialogs';
import { BoardChat } from './boardChat';
import { applyReorder, type Reorder } from './ordering';
import { LoadError, Loading, MemberAvatar } from './ui';

const ListColumn = styled(Paper)(({ theme }) => ({
  width: 'min(82vw, 310px)',
  flex: '0 0 auto',
  alignSelf: 'flex-start',
  padding: theme.spacing(1.5),
  backgroundColor: theme.palette.background.default,
}));

type Editor =
  | { kind: 'renameBoard' | 'deleteBoard' | 'invite' | 'createList' }
  | { kind: 'renameList' | 'deleteList' | 'createCard'; list: BoardList }
  | { kind: 'editCard'; list: BoardList; card: Card; focusComments?: boolean }
  | { kind: 'deleteCard'; list: BoardList; card: Card };

const listDragId = (id: string) => `list:${id}`;
const prettyDueDate = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' });
const boardSensors = [
  PointerSensor.configure({
    activationConstraints: (event) => event.pointerType === 'touch'
      ? [new PointerActivationConstraints.Delay({ value: 250, tolerance: 5 })]
      : [new PointerActivationConstraints.Distance({ value: 5 })],
  }),
  KeyboardSensor.configure({ keyboardCodes: { ...KeyboardSensor.defaults.keyboardCodes, start: ['Space'] } }),
];
const dragSurface = { cursor: 'grab', touchAction: 'none', '&:active': { cursor: 'grabbing' } };

function keepCardsInReactLists(event: DragOverEvent) {
  const { source, target } = event.operation;
  if (isSortable(source) && isSortable(target) && source.type === 'card' && source.group !== target.group) {
    // Let React move the card across lists after drop instead of reparenting its DOM node during drag.
    event.preventDefault();
  }
}

export default function BoardPage() {
  const { boardId = '' } = useParams();
  const user = useOutletContext<User>();
  const result = useQuery({
    queryKey: boardKey(user.id, boardId),
    queryFn: ({ signal }) => boardsApi.get(boardId, signal),
  });
  if (result.isPending) return <Loading label="Loading board" />;
  const inaccessible = result.error instanceof ApiError && [403, 404].includes(result.error.status);
  if (!result.data || inaccessible) {
    return (
      <Stack spacing={2} sx={{ alignItems: 'flex-start' }}>
        <Button component={Link} to="/" startIcon={<ArrowBackIcon />}>Your boards</Button>
        <LoadError error={result.error} retry={inaccessible ? undefined : () => void result.refetch()} />
      </Stack>
    );
  }
  return <BoardWorkspace key={boardId} board={result.data} user={user} />;
}

function BoardWorkspace({ board, user }: { board: Board; user: User }) {
  const query = useQueryClient();
  const navigate = useNavigate();
  const [search, setSearch] = useSearchParams();
  const [localEditor, setEditor] = useState<Editor | null>(null);
  const linkedId = search.get('card');
  const linkedList = linkedId ? board.lists.find(({ cards }) => cards.some(({ id }) => id === linkedId)) : undefined;
  const linkedCard = linkedList?.cards.find(({ id }) => id === linkedId);
  const editor: Editor | null = linkedList && linkedCard
    ? { kind: 'editCard', list: linkedList, card: linkedCard, focusComments: search.get('comments') === '1' }
    : localEditor;
  const [mineOnly, setMineOnly] = useState(false);
  const [notice, setNotice] = useState('');
  const key = boardKey(user.id, board.id);
  const owner = board.owner_id === user.id;
  const close = () => {
    setEditor(null);
    if (linkedId) {
      const next = new URLSearchParams(search);
      next.delete('card');
      next.delete('comments');
      setSearch(next, { replace: true });
    }
  };
  const refreshBoard = () => query.invalidateQueries({ queryKey: key });
  const refreshBoards = () => query.invalidateQueries({ queryKey: boardsKey(user.id) });

  const order = useMutation({
    mutationFn: async (change: Reorder) => {
      if (change.kind === 'list') {
        await boardsApi.updateList(board.id, change.id, { position: change.position });
      } else {
        await boardsApi.updateCard(board.id, change.from, change.id, { list_id: change.to, position: change.position });
      }
    },
    onMutate: async (change) => {
      await query.cancelQueries({ queryKey: key });
      const before = query.getQueryData<Board>(key);
      if (before) query.setQueryData(key, applyReorder(before, change));
      return before;
    },
    onError: (error, _change, before) => {
      if (before) query.setQueryData(key, before);
      setNotice(`Move failed: ${errorMessage(error)}`);
    },
    onSettled: refreshBoard,
  });

  const changeBoard = useMutation({
    mutationFn: (change: () => Promise<unknown>) => change(),
    onSuccess: refreshBoard,
  });
  const deleteBoard = useMutation({
    mutationFn: () => boardsApi.remove(board.id),
    onSuccess: () => {
      query.removeQueries({ queryKey: boardsKey(user.id) });
      void navigate('/', { replace: true });
    },
  });

  function finishDrag(event: DragEndEvent) {
    if (order.isPending || event.canceled) return;
    const { source, target } = event.operation;
    if (!source || !target) return;

    if (source.type === 'list') {
      const items = board.lists.map(({ id }) => listDragId(id));
      const from = items.indexOf(String(source.id));
      const position = move(items, event).indexOf(String(source.id));
      if (from >= 0 && position >= 0 && from !== position) {
        order.mutate({ kind: 'list', id: board.lists[from].id, position });
      }
    } else if (source.type === 'card' && !mineOnly) {
      const id = String(source.id);
      const from = board.lists.find(({ cards }) => cards.some((card) => card.id === id));
      if (!from) return;
      const appendTo = board.lists.find((list) => list.id === target.id);
      if (appendTo) {
        const position = appendTo.cards.length - (appendTo.id === from.id ? 1 : 0);
        if (appendTo.id !== from.id || from.cards[position]?.id !== id) {
          order.mutate({ kind: 'card', id, from: from.id, to: appendTo.id, position });
        }
        return;
      }
      const items = Object.fromEntries(board.lists.map(({ id, cards }) => [id, cards.map((card) => card.id)]));
      const reordered = move(items, event);
      for (const [to, cardIds] of Object.entries(reordered)) {
        const position = cardIds.indexOf(id);
        if (position >= 0 && (to !== from.id || from.cards[position]?.id !== id)) {
          order.mutate({ kind: 'card', id, from: from.id, to, position });
          return;
        }
      }
    }
  }

  function editDialog() {
    if (!editor) return null;
    switch (editor.kind) {
      case 'renameBoard':
        return <TitleDialog title="Rename board" action="Save changes" initialValue={board.title}
          onClose={close} onSave={(title) => changeBoard.mutateAsync(async () => {
            await boardsApi.rename(board.id, title);
            await refreshBoards();
          })} />;
      case 'deleteBoard':
        return <DeleteDialog title="Delete board?" detail={`“${board.title}” and its lists and cards will be permanently deleted.`}
          onClose={close} onDelete={() => deleteBoard.mutateAsync()} />;
      case 'invite':
        return <InviteDialog boardId={board.id} userId={user.id} members={board.members} onClose={close}
          onInvite={(username) => changeBoard.mutateAsync(() => boardsApi.invite(board.id, username))} />;
      case 'createList':
        return <TitleDialog title="Create list" action="Create list" onClose={close}
          onSave={(title) => changeBoard.mutateAsync(() => boardsApi.createList(board.id, title))} />;
      case 'renameList':
        return <TitleDialog title="Rename list" action="Save changes" initialValue={editor.list.title} onClose={close}
          onSave={(title) => changeBoard.mutateAsync(() => boardsApi.updateList(board.id, editor.list.id, { title }))} />;
      case 'deleteList':
        return <DeleteDialog title="Delete list?" detail={`“${editor.list.title}” and all its cards will be permanently deleted.`}
          onClose={close} onDelete={() => changeBoard.mutateAsync(() => boardsApi.removeList(board.id, editor.list.id))} />;
      case 'createCard':
        return <CardDialog list={editor.list} lists={board.lists} members={board.members} onClose={close}
          onSave={(fields) => changeBoard.mutateAsync(() => boardsApi.createCard(board.id, editor.list.id, fields))} />;
      case 'editCard':
        return <CardDialog key={editor.card.id} edit={{ card: editor.card, boardId: board.id, userId: user.id, focusComments: editor.focusComments }}
          list={editor.list} lists={board.lists} members={board.members} onClose={close}
          onSave={(fields, listId) => changeBoard.mutateAsync(() => boardsApi.updateCard(board.id, editor.list.id, editor.card.id, {
            ...fields, ...(listId === editor.list.id ? {} : { list_id: listId }),
          }))} />;
      case 'deleteCard':
        return <DeleteDialog title="Delete card?" detail={`“${editor.card.title}” will be permanently deleted.`}
          onClose={close} onDelete={() => changeBoard.mutateAsync(() => boardsApi.removeCard(board.id, editor.list.id, editor.card.id))} />;
    }
  }

  return (
    <Stack spacing={2} sx={{ minWidth: 0 }}>
      <Box><Button component={Link} to="/" startIcon={<ArrowBackIcon />}>Your boards</Button></Box>
      <Stack direction={{ xs: 'column', md: 'row' }} sx={{ alignItems: { md: 'center' }, justifyContent: 'space-between' }} spacing={2}>
        <Stack direction="row" spacing={0.5} sx={{ minWidth: 0, alignItems: 'center' }}>
          <Typography component="h1" variant="h4" sx={{ overflowWrap: 'anywhere' }}>{board.title}</Typography>
          {owner && (
            <>
              <Tooltip title="Rename board"><IconButton aria-label="Rename board" onClick={() => setEditor({ kind: 'renameBoard' })}><EditOutlinedIcon /></IconButton></Tooltip>
              <Tooltip title="Delete board"><IconButton aria-label="Delete board" onClick={() => setEditor({ kind: 'deleteBoard' })}><DeleteOutlinedIcon /></IconButton></Tooltip>
            </>
          )}
        </Stack>
        <Stack direction="row" spacing={2} useFlexGap sx={{ flexWrap: 'wrap', alignItems: 'center' }}>
          <Tooltip title={board.members.map(({ username }) => username).join(', ')}>
            <Badge badgeContent={board.members.length} color="primary">
              <GroupOutlinedIcon aria-label={`${board.members.length} board members`} color="action" />
            </Badge>
          </Tooltip>
          {owner && <Button startIcon={<PersonAddAltOutlinedIcon />} onClick={() => setEditor({ kind: 'invite' })}>Invite member</Button>}
          <BoardChat boardId={board.id} user={user} />
          <FormControlLabel sx={{ m: 0 }} control={<Switch checked={mineOnly} disabled={order.isPending}
            onChange={(_, enabled) => setMineOnly(enabled)} />} label="My cards" />
          <Button variant="contained" startIcon={<AddIcon />} onClick={() => setEditor({ kind: 'createList' })}>Add list</Button>
        </Stack>
      </Stack>
      {mineOnly && <Typography variant="body2" color="text.secondary">Showing only cards assigned to you. Turn off the filter to drag cards.</Typography>}
      {board.lists.length === 0 && (
        <Paper variant="outlined" sx={{ p: 3 }}>
          <Typography variant="h6">Start with a list</Typography>
          <Typography color="text.secondary">Add lists to organize your work into stages.</Typography>
        </Paper>
      )}
      <DragDropProvider sensors={boardSensors} onDragOver={keepCardsInReactLists} onDragEnd={finishDrag}>
        <Box sx={{ display: 'flex', gap: 2, overflowX: 'auto', pb: 2 }}>
          {board.lists.map((list, index) => (
            <BoardColumn
              key={list.id}
              list={list}
              index={index}
              members={board.members}
              userId={user.id}
              mineOnly={mineOnly}
              ordering={order.isPending}
              setEditor={setEditor}
            />
          ))}
        </Box>
      </DragDropProvider>
      {editDialog()}
      <Snackbar open={Boolean(notice)} autoHideDuration={6500} onClose={() => setNotice('')}>
        <Alert severity="error" onClose={() => setNotice('')}>{notice}</Alert>
      </Snackbar>
    </Stack>
  );
}

function BoardColumn({ list, index, members, userId, mineOnly, ordering, setEditor }: {
  list: BoardList;
  index: number;
  members: Member[];
  userId: string;
  mineOnly: boolean;
  ordering: boolean;
  setEditor: (editor: Editor) => void;
}) {
  const sortable = useSortable({
    id: listDragId(list.id), index, group: 'lists', type: 'list', accept: 'list', disabled: ordering,
  });
  const cards = mineOnly ? list.cards.filter(({ assignee_id }) => assignee_id === userId) : list.cards;

  return (
    <ListColumn ref={sortable.ref} role="region" aria-label={list.title} variant="outlined">
      <Stack spacing={1}>
        <Stack direction="row" sx={{ alignItems: 'center', gap: 0.25 }}>
          <Typography component="h2" variant="subtitle1" sx={{ flex: 1, fontWeight: 700, overflowWrap: 'anywhere' }}>
            <Box component="span" ref={sortable.handleRef} tabIndex={ordering ? undefined : 0}
              aria-keyshortcuts={ordering ? undefined : 'Space'} sx={{ display: 'block', ...(!ordering && dragSurface) }}>
              {list.title}
            </Box>
          </Typography>
          <Tooltip title="Rename list"><IconButton size="small" aria-label={`Rename list ${list.title}`}
            onClick={() => setEditor({ kind: 'renameList', list })}><EditOutlinedIcon fontSize="small" /></IconButton></Tooltip>
          <Tooltip title="Delete list"><IconButton size="small" aria-label={`Delete list ${list.title}`}
            onClick={() => setEditor({ kind: 'deleteList', list })}><DeleteOutlinedIcon fontSize="small" /></IconButton></Tooltip>
        </Stack>
        {cards.map((card, index) => (
          <BoardCard
            key={card.id}
            card={card}
            index={index}
            assignee={members.find(({ id }) => id === card.assignee_id)}
            disabled={ordering || mineOnly}
            onEdit={() => setEditor({ kind: 'editCard', list, card })}
            onComments={() => setEditor({ kind: 'editCard', list, card, focusComments: true })}
            onDelete={() => setEditor({ kind: 'deleteCard', list, card })}
          />
        ))}
        {mineOnly && cards.length === 0 && <Typography variant="body2" color="text.secondary" sx={{ p: 1 }}>No cards assigned to you.</Typography>}
        {!mineOnly && <CardDropArea listId={list.id} empty={cards.length === 0} disabled={ordering} />}
        <Button startIcon={<AddIcon />} onClick={() => setEditor({ kind: 'createCard', list })}>Add card</Button>
      </Stack>
    </ListColumn>
  );
}

function BoardCard({ card, index, assignee, disabled, onEdit, onComments, onDelete }: {
  card: Card;
  index: number;
  assignee?: Member;
  disabled: boolean;
  onEdit: () => void;
  onComments: () => void;
  onDelete: () => void;
}) {
  const sortable = useSortable({
    id: card.id, index, group: card.list_id, type: 'card', accept: 'card', disabled,
  });
  return (
    <MuiCard ref={sortable.ref} variant="outlined" sx={{ bgcolor: 'background.paper', opacity: sortable.isDragging ? 0.82 : 1 }}>
      <Stack direction="row" sx={{ alignItems: 'flex-start' }}>
        <CardActionArea ref={sortable.handleRef} onClick={onEdit} aria-label={`Edit card ${card.title}`}
          aria-keyshortcuts={disabled ? undefined : 'Space Enter'}
          sx={{ flex: 1, minWidth: 0, alignSelf: 'stretch', ...(!disabled && dragSurface) }}>
          <CardContent sx={{ p: 1 }}>
            <Typography component="h3" variant="body2" sx={{ fontWeight: 600, overflowWrap: 'anywhere' }}>
              {card.title}
            </Typography>
            <Stack direction="row" spacing={1} sx={{ alignItems: 'center', mt: 1 }}>
              {assignee && <MemberAvatar member={assignee} />}
              {card.due_date && <Typography component="time" dateTime={card.due_date} variant="caption" color="text.secondary">
                Due {prettyDueDate.format(new Date(card.due_date))}
              </Typography>}
            </Stack>
          </CardContent>
        </CardActionArea>
        <Tooltip title="Comments"><IconButton size="small" aria-label={`Comments for ${card.title}`} onClick={onComments}>
          <CommentOutlinedIcon fontSize="small" />
        </IconButton></Tooltip>
        <Tooltip title="Delete card"><IconButton size="small" aria-label={`Delete card ${card.title}`} onClick={onDelete}>
          <DeleteOutlinedIcon fontSize="small" />
        </IconButton></Tooltip>
      </Stack>
    </MuiCard>
  );
}

function CardDropArea({ listId, empty, disabled }: { listId: string; empty: boolean; disabled: boolean }) {
  const { ref, isDropTarget } = useDroppable({ id: listId, accept: 'card', disabled });
  return (
    <Box ref={ref} sx={{
      border: '1px dashed', minHeight: empty ? 56 : 24, display: 'grid', placeItems: 'center', borderRadius: 1,
      borderColor: isDropTarget ? 'primary.main' : empty ? 'divider' : 'transparent',
      bgcolor: isDropTarget ? 'action.selected' : 'transparent',
    }}>
      {empty && <Typography variant="caption" color="text.secondary">Drop cards here</Typography>}
    </Box>
  );
}
