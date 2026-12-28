import { Link } from '@inertiajs/react';
import { ChevronLeft, ChevronRight } from 'lucide-react';

export interface AdminPaginationProps {
    previous: string;
    next: string;
}

export function AdminPagination({ previous, next }: AdminPaginationProps) {
    if (!previous && !next) return null;

    return (
        <nav className="admin-card-footer admin-pagination" aria-label="Results pagination">
            {previous ? (
                <Link className="btn" href={previous}>
                    <ChevronLeft size={15} aria-hidden="true" /> Previous
                </Link>
            ) : (
                <span />
            )}
            {next && (
                <Link className="btn" href={next}>
                    Next <ChevronRight size={15} aria-hidden="true" />
                </Link>
            )}
        </nav>
    );
}
