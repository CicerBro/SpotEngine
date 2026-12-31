export interface SharedPageProps {
    [key: string]: unknown;
    name?: string;
    status?: string;
    registrationOpen?: boolean;
    passwordResetsEnabled?: boolean;
    auth?: {
        user: {
            id: string | number;
            name: string;
            username: string;
            email: string;
            is_admin: boolean;
            time_zone: string | null;
        } | null;
        requires_two_factor_enrollment?: boolean;
    };
}
