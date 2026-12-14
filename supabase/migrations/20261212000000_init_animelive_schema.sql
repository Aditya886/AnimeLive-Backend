-- AnimeLive Backend — Initial Supabase Schema, RLS Policies, and Admin RPCs
-- Derived from internal/api/v1/{account.go,sync.go,importexport.go,notify.go,supabase.go}
-- and internal/auth/middleware.go.
-- Safe to run on a fresh Supabase project (idempotent DDL).

-- ============================================================================
-- 1. PROFILES
-- ============================================================================
create table if not exists public.profiles (
  id uuid primary key references auth.users(id) on delete cascade,
  username text unique,
  display_name text,
  avatar_url text,
  bio text,
  location text,
  socials jsonb not null default '{}'::jsonb,
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now()
);

create index if not exists idx_profiles_username on public.profiles (username);

alter table public.profiles enable row level security;

drop policy if exists "profiles_select_public" on public.profiles;
create policy "profiles_select_public"
  on public.profiles for select
  using (true);

drop policy if exists "profiles_insert_own" on public.profiles;
create policy "profiles_insert_own"
  on public.profiles for insert
  to authenticated
  with check (auth.uid() = id);

drop policy if exists "profiles_update_own" on public.profiles;
create policy "profiles_update_own"
  on public.profiles for update
  to authenticated
  using (auth.uid() = id)
  with check (auth.uid() = id);

-- Automatically provision a profile row when a new auth.users record is created.
create or replace function public.handle_new_user()
returns trigger
language plpgsql
security definer
set search_path = public
as $$
begin
  insert into public.profiles (id, username, display_name)
  values (
    new.id,
    coalesce(new.raw_user_meta_data ->> 'username', 'user_' || left(new.id::text, 8)),
    coalesce(new.raw_user_meta_data ->> 'display_name', new.raw_user_meta_data ->> 'full_name')
  )
  on conflict (id) do nothing;
  return new;
end;
$$;

drop trigger if exists on_auth_user_created on auth.users;
create trigger on_auth_user_created
  after insert on auth.users
  for each row execute function public.handle_new_user();

-- ============================================================================
-- 2. FAVORITES
-- ============================================================================
create table if not exists public.favorites (
  id bigint generated always as identity primary key,
  user_id uuid not null references auth.users(id) on delete cascade,
  media_id integer not null,
  media_type text not null default 'anime' check (media_type in ('anime', 'manga')),
  added_at timestamptz not null default now(),
  unique (user_id, media_id, media_type)
);

create index if not exists idx_favorites_user_added
  on public.favorites (user_id, added_at desc);

alter table public.favorites enable row level security;

drop policy if exists "favorites_own_all" on public.favorites;
create policy "favorites_own_all"
  on public.favorites for all
  to authenticated
  using (auth.uid() = user_id)
  with check (auth.uid() = user_id);

-- ============================================================================
-- 3. BOOKMARKS
-- ============================================================================
create table if not exists public.bookmarks (
  id bigint generated always as identity primary key,
  user_id uuid not null references auth.users(id) on delete cascade,
  anime_id integer not null,
  title text,
  image text,
  added_at bigint not null default (extract(epoch from now()) * 1000)::bigint,
  status text not null default 'CURRENT'
    check (status in ('CURRENT', 'PLANNING', 'COMPLETED', 'PAUSED', 'DROPPED', 'REPEATING')),
  total_episodes integer not null default 0,
  unique (user_id, anime_id)
);

create index if not exists idx_bookmarks_user_id on public.bookmarks (user_id);
create index if not exists idx_bookmarks_anime_user on public.bookmarks (anime_id, user_id);

alter table public.bookmarks enable row level security;

drop policy if exists "bookmarks_own_all" on public.bookmarks;
create policy "bookmarks_own_all"
  on public.bookmarks for all
  to authenticated
  using (auth.uid() = user_id)
  with check (auth.uid() = user_id);

-- ============================================================================
-- 4. WATCH HISTORY
-- ============================================================================
create table if not exists public.watch_history (
  id bigint generated always as identity primary key,
  user_id uuid not null references auth.users(id) on delete cascade,
  anime_id integer not null,
  anime_title text,
  anime_image text,
  episode_number integer not null,
  progress double precision not null default 0,
  duration double precision not null default 0,
  "timestamp" bigint not null default (extract(epoch from now()) * 1000)::bigint,
  unique (user_id, anime_id, episode_number)
);

create index if not exists idx_watch_history_user_ts
  on public.watch_history (user_id, "timestamp" desc);
create index if not exists idx_watch_history_user_anime_ep
  on public.watch_history (user_id, anime_id asc, episode_number desc);

alter table public.watch_history enable row level security;

drop policy if exists "watch_history_own_all" on public.watch_history;
create policy "watch_history_own_all"
  on public.watch_history for all
  to authenticated
  using (auth.uid() = user_id)
  with check (auth.uid() = user_id);

-- ============================================================================
-- 5. ANIME PROGRESS
-- ============================================================================
create table if not exists public.anime_progress (
  id bigint generated always as identity primary key,
  user_id uuid not null references auth.users(id) on delete cascade,
  anime_id integer not null,
  episode integer not null default 0,
  position_sec integer not null default 0,
  completed boolean not null default false,
  updated_at timestamptz not null default now(),
  unique (user_id, anime_id)
);

alter table public.anime_progress enable row level security;

drop policy if exists "anime_progress_own_all" on public.anime_progress;
create policy "anime_progress_own_all"
  on public.anime_progress for all
  to authenticated
  using (auth.uid() = user_id)
  with check (auth.uid() = user_id);

-- ============================================================================
-- 6. EPISODE RATINGS
-- ============================================================================
create table if not exists public.episode_ratings (
  id bigint generated always as identity primary key,
  user_id uuid not null references auth.users(id) on delete cascade,
  anime_id integer not null,
  episode_number integer not null,
  score integer not null check (score >= 1 and score <= 10),
  created_at timestamptz not null default now(),
  unique (user_id, anime_id, episode_number)
);

create index if not exists idx_episode_ratings_user_anime
  on public.episode_ratings (user_id, anime_id, episode_number asc);

alter table public.episode_ratings enable row level security;

drop policy if exists "episode_ratings_own_all" on public.episode_ratings;
create policy "episode_ratings_own_all"
  on public.episode_ratings for all
  to authenticated
  using (auth.uid() = user_id)
  with check (auth.uid() = user_id);

-- ============================================================================
-- 7. USER SETTINGS (also stores OAuth sync_tokens per user)
-- ============================================================================
create table if not exists public.user_settings (
  id bigint generated always as identity primary key,
  user_id uuid not null references auth.users(id) on delete cascade,
  key text not null,
  value jsonb,
  updated_at timestamptz not null default now(),
  unique (user_id, key)
);

alter table public.user_settings enable row level security;

drop policy if exists "user_settings_own_all" on public.user_settings;
create policy "user_settings_own_all"
  on public.user_settings for all
  to authenticated
  using (auth.uid() = user_id)
  with check (auth.uid() = user_id);

-- ============================================================================
-- 8. NOTIFICATIONS
-- ============================================================================
create table if not exists public.notifications (
  id uuid primary key default gen_random_uuid(),
  user_id uuid not null references auth.users(id) on delete cascade,
  type text not null,
  message text not null,
  anime_id integer,
  read boolean not null default false,
  created_at timestamptz not null default now()
);

create index if not exists idx_notifications_user_created
  on public.notifications (user_id, created_at desc);
create index if not exists idx_notifications_dedupe
  on public.notifications (type, anime_id, message, user_id);

alter table public.notifications enable row level security;

drop policy if exists "notifications_select_own" on public.notifications;
create policy "notifications_select_own"
  on public.notifications for select
  to authenticated
  using (auth.uid() = user_id);

drop policy if exists "notifications_update_own" on public.notifications;
create policy "notifications_update_own"
  on public.notifications for update
  to authenticated
  using (auth.uid() = user_id)
  with check (auth.uid() = user_id);

drop policy if exists "notifications_delete_own" on public.notifications;
create policy "notifications_delete_own"
  on public.notifications for delete
  to authenticated
  using (auth.uid() = user_id);
-- Note: Inserts are performed server-side by notify.go using service_role (bypasses RLS).

-- ============================================================================
-- 9. ADMIN ACCESS & RPC FUNCTIONS (is_admin, admin_stats)
-- ============================================================================
-- Separate table with RLS enabled and NO client write policies so ordinary
-- users can never grant themselves admin privileges.
create table if not exists public.admin_users (
  user_id uuid primary key references auth.users(id) on delete cascade,
  created_at timestamptz not null default now()
);

alter table public.admin_users enable row level security;

create or replace function public.is_admin()
returns boolean
language sql
stable
security definer
set search_path = public
as $$
  select exists (
    select 1 from public.admin_users where user_id = auth.uid()
  );
$$;

revoke all on function public.is_admin() from public;
grant execute on function public.is_admin() to authenticated;

create or replace function public.admin_stats()
returns jsonb
language plpgsql
stable
security definer
set search_path = public
as $$
begin
  if not public.is_admin() then
    raise exception 'forbidden' using errcode = '42501';
  end if;

  return jsonb_build_object(
    'users', (select count(*) from public.profiles),
    'favorites', (select count(*) from public.favorites),
    'bookmarks', (select count(*) from public.bookmarks),
    'watch_history', (select count(*) from public.watch_history),
    'anime_progress', (select count(*) from public.anime_progress),
    'episode_ratings', (select count(*) from public.episode_ratings),
    'notifications', (select count(*) from public.notifications)
  );
end;
$$;

revoke all on function public.admin_stats() from public;
grant execute on function public.admin_stats() to authenticated;
