import '../css/app.css';
import { createInertiaApp } from '@inertiajs/react';

void createInertiaApp({
    serverHead: true,
    title: (title) => (title ? `${title} | SpotEngine` : 'SpotEngine'),
    progress: {
        color: '#2563eb',
        showSpinner: false,
    },
});
