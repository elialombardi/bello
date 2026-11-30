import { Box } from '@mui/material';
import type { Element, Root, RootContent, Text } from 'hast';
import Markdown from 'react-markdown';
import rehypeHighlight from 'rehype-highlight';

function rehypeMentions(names: readonly string[]) {
  function visit<T extends RootContent>(nodes: T[]): (T | Element | Text)[] {
    const children: (T | Element | Text)[] = [];
    for (const child of nodes) {
      if (child.type === 'element' && child.tagName !== 'pre' && child.tagName !== 'code') {
        child.children = visit(child.children);
      }
      if (child.type !== 'text') {
        children.push(child);
        continue;
      }
      let end = 0;
      for (const match of child.value.matchAll(/(^|[^a-z0-9_.+@-])(@[a-z0-9][a-z0-9_-]*)/gi)) {
        if (!names.includes(match[2].slice(1).toLowerCase())) continue;
        const start = match.index + match[1].length;
        children.push({ type: 'text', value: child.value.slice(end, start) }, {
          type: 'element', tagName: 'span', properties: { className: ['comment-mention'] },
          children: [{ type: 'text', value: match[2] }],
        });
        end = start + match[2].length;
      }
      children.push(end ? { type: 'text', value: child.value.slice(end) } : child);
    }
    return children;
  }
  return (tree: Root) => {
    if (names.length) tree.children = visit(tree.children);
  };
}

export default function CommentMarkdown({ body, mentions }: { body: string; mentions: string[] }) {
  return (
    <Box sx={(theme) => ({
      typography: 'body2', overflowWrap: 'anywhere',
      '& > :first-child': { mt: 0 }, '& > :last-child': { mb: 0 },
      '& p': { whiteSpace: 'pre-line' },
      '& a, & .comment-mention': { color: 'primary.main' },
      '& .comment-mention': { fontWeight: 700 },
      '& blockquote': { mx: 0, pl: 1.5, borderLeft: 2, borderColor: 'divider', color: 'text.secondary' },
      '& code': { bgcolor: 'action.hover', borderRadius: 0.5, px: 0.5 },
      '& pre': { overflowX: 'auto', bgcolor: 'background.default', border: 1, borderColor: 'divider', borderRadius: 1, p: 1.5 },
      '& pre code': { bgcolor: 'transparent', p: 0 },
      '& .hljs-keyword, & .hljs-selector-tag, & .hljs-meta': { color: 'primary.main' },
      '& .hljs-string, & .hljs-regexp, & .hljs-addition': { color: theme.palette.mode === 'dark' ? 'success.light' : 'success.dark' },
      '& .hljs-number, & .hljs-literal, & .hljs-attr': { color: theme.palette.mode === 'dark' ? 'warning.light' : 'warning.dark' },
      '& .hljs-title, & .hljs-built_in, & .hljs-type': { color: theme.palette.mode === 'dark' ? 'info.light' : 'info.dark' },
      '& .hljs-comment, & .hljs-quote': { color: 'text.secondary' },
      '& .hljs-deletion': { color: theme.palette.mode === 'dark' ? 'error.light' : 'error.dark' },
      '& .hljs-strong': { fontWeight: 700 }, '& .hljs-emphasis': { fontStyle: 'italic' },
    })}>
      <Markdown skipHtml rehypePlugins={[[rehypeMentions, mentions], rehypeHighlight]}
        components={{
          a: ({ node: _node, ...props }) => <a {...props} target="_blank" rel="noopener noreferrer" />,
          img: ({ alt }) => alt ?? null,
        }}>
        {body}
      </Markdown>
    </Box>
  );
}
