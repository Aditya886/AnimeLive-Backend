-- AnimeLive Backend — Native Anime Comments Table & RLS Policies
-- Matches internal/api/v1/comments.go and frontend commentService.ts.
-- Safe to run on an existing Supabase project (idempotent DDL).

create table if not exists public.anime_comments (
  id uuid primary key default gen_random_uuid(),
  anime_id text not null,
  user_id uuid not null references auth.users(id) on delete cascade,
  parent_id uuid references public.anime_comments(id) on delete cascade,
  content text not null check (char_length(content) <= 2000),
  is_deleted boolean not null default false,
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now()
);

create index if not exists idx_anime_comments_anime_parent_created
  on public.anime_comments (anime_id, parent_id, created_at desc);

create index if not exists idx_anime_comments_parent_created
  on public.anime_comments (parent_id, created_at asc)
  where parent_id is not null;

create index if not exists idx_anime_comments_user_id
  on public.anime_comments (user_id);

alter table public.anime_comments enable row level security;

-- Public read access for comments (matches public GET endpoints).
drop policy if exists "anime_comments_select_public" on public.anime_comments;
create policy "anime_comments_select_public"
  on public.anime_comments for select
  using (true);

-- Authenticated users can only insert comments as themselves (non-deleted, non-empty).
drop policy if exists "anime_comments_insert_own" on public.anime_comments;
create policy "anime_comments_insert_own"
  on public.anime_comments for insert
  to authenticated
  with check (
    auth.uid() = user_id
    and is_deleted = false
    and char_length(btrim(content)) between 1 and 2000
  );

-- Authenticated users can only update or soft-delete their own comments.
drop policy if exists "anime_comments_update_own" on public.anime_comments;
create policy "anime_comments_update_own"
  on public.anime_comments for update
  to authenticated
  using (auth.uid() = user_id)
  with check (
    auth.uid() = user_id
    and (
      (is_deleted = false and char_length(btrim(content)) between 1 and 2000)
      or (is_deleted = true and content = '')
    )
  );

-- Authenticated users can only delete their own comments.
drop policy if exists "anime_comments_delete_own" on public.anime_comments;
create policy "anime_comments_delete_own"
  on public.anime_comments for delete
  to authenticated
  using (auth.uid() = user_id);
