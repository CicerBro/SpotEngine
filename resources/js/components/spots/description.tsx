import { ExternalLink } from 'lucide-react';
import { Fragment, type ReactNode } from 'react';

export interface DescriptionNode {
    kind: string;
    text?: string;
    href?: string;
    value?: string;
    size?: number;
    children?: DescriptionNode[];
}

export function webHref(raw: string | null | undefined) {
    if (!raw || !/^https?:\/\//i.test(raw)) return;
    try {
        const url = new URL(raw);
        if (url.protocol === 'https:' || url.protocol === 'http:') return url.href;
    } catch {
        return;
    }
}

export function SpotDescription({ nodes }: { nodes: DescriptionNode[] }) {
    return <div className="spot-description">{renderNodes(nodes)}</div>;
}

function renderNodes(nodes: DescriptionNode[] | undefined): ReactNode {
    return nodes?.map((node, index) => <Fragment key={index}>{renderNode(node)}</Fragment>);
}

function renderNode(node: DescriptionNode): ReactNode {
    const content = node.children?.length ? renderNodes(node.children) : node.text;

    switch (node.kind) {
        case 'text':
            return node.text;
        case 'bold':
            return <strong>{content}</strong>;
        case 'italic':
            return <em>{content}</em>;
        case 'underline':
            return <u>{content}</u>;
        case 'strike':
            return <s>{content}</s>;
        case 'break':
            return <br />;
        case 'imageLink':
        case 'link': {
            const href = webHref(node.href);
            if (!href) return content || node.href;
            const label = node.kind === 'imageLink' ? 'View image' : content || href;
            return (
                <a href={href} target="_blank" rel="noopener noreferrer">
                    {label}
                    <ExternalLink size={12} aria-hidden="true" />
                </a>
            );
        }
        case 'quote':
            return (
                <blockquote>
                    {node.value && <cite>{node.value}</cite>}
                    {content}
                </blockquote>
            );
        case 'spoiler':
            return (
                <details>
                    <summary>{node.value || 'Spoiler'}</summary>
                    {content}
                </details>
            );
        case 'code':
            return (
                <pre tabIndex={0}>
                    <code>{content}</code>
                </pre>
            );
        case 'pre':
            return <pre tabIndex={0}>{content}</pre>;
        case 'orderedList':
            return <ol>{renderNodes(node.children?.filter(({ kind }) => kind === 'listItem'))}</ol>;
        case 'unorderedList':
            return <ul>{renderNodes(node.children?.filter(({ kind }) => kind === 'listItem'))}</ul>;
        case 'listItem':
            return <li>{content}</li>;
        case 'table':
            return (
                <div className="description-table" tabIndex={0} role="region" aria-label="Description table">
                    <table>
                        <tbody>{renderNodes(node.children?.filter(({ kind }) => kind === 'tableRow'))}</tbody>
                    </table>
                </div>
            );
        case 'tableRow':
            return (
                <tr>
                    {renderNodes(node.children?.filter(({ kind }) => kind === 'tableHeader' || kind === 'tableCell'))}
                </tr>
            );
        case 'tableHeader':
            return <th scope="col">{content}</th>;
        case 'tableCell':
            return <td>{content}</td>;
        case 'align':
            return (
                <div className="description-align" data-align={node.value}>
                    {content}
                </div>
            );
        case 'color':
            return content;
        case 'size':
            if (typeof node.size === 'number' && node.size >= 8 && node.size <= 72) {
                const rem = Math.min(1.75, Math.max(0.75, Math.round((node.size / 16) * 100) / 100));
                return <span style={{ fontSize: `${rem}rem` }}>{content}</span>;
            }
            return content;
        default:
            return textContent(node);
    }
}

function textContent(node: DescriptionNode): string {
    if (node.text) return node.text;
    return node.children?.map(textContent).join('') || '';
}
