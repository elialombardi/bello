import { arrayMove } from '@dnd-kit/helpers';
import type { Board } from './api';

export type Reorder =
  | { kind: 'list'; id: string; position: number }
  | { kind: 'card'; id: string; from: string; to: string; position: number };

export function applyReorder(board: Board, reorder: Reorder): Board {
  if (reorder.kind === 'list') {
    const from = board.lists.findIndex(({ id }) => id === reorder.id);
    if (from < 0 || reorder.position < 0 || reorder.position >= board.lists.length) return board;
    const lists = arrayMove(board.lists, from, reorder.position).map((list, position) => ({ ...list, position }));
    return { ...board, lists };
  }

  const source = board.lists.find(({ id }) => id === reorder.from);
  const target = board.lists.find(({ id }) => id === reorder.to);
  const card = source?.cards.find(({ id }) => id === reorder.id);
  if (!source || !target || !card) return board;
  const sameList = source.id === target.id;
  const destinationSize = target.cards.length - (sameList ? 1 : 0);
  if (reorder.position < 0 || reorder.position > destinationSize) return board;

  const lists = board.lists.map((list) => {
    if (list.id !== source.id && list.id !== target.id) return list;
    const cards = list.cards.filter(({ id }) => id !== card.id);
    if (list.id === target.id) {
      cards.splice(reorder.position, 0, { ...card, list_id: target.id });
    }
    return { ...list, cards: cards.map((item, position) => ({ ...item, position })) };
  });
  return { ...board, lists };
}
