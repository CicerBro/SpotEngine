export interface SharedPageProps {
    [key: string]: unknown;
    name?: string;
    status?: string;
    registrationOpen?: boolean;
    auth?: {
        user: { id: string | number; name: string; username: string; email: string; is_admin: boolean } | null;
        requires_two_factor_enrollment?: boolean;
    };
}
