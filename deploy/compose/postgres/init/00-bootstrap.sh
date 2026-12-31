#!/bin/sh
# 首次初始化（仅空数据卷执行）：角色 control_app / knowledge_app、schema、授权限
# 与 deploy/compose.yaml 的 postgres 服务配套；T-P1-05 迁移（migrations/control）在 schema 内建表
set -eu

psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" <<-EOSQL
  -- 应用角色（CRUD，仅自己 schema；无 DDL、无跨 schema）
  DO \$\$ BEGIN
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'control_app') THEN
      CREATE ROLE control_app LOGIN PASSWORD '${CONTROL_APP_PASSWORD}';
    END IF;
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'knowledge_app') THEN
      CREATE ROLE knowledge_app LOGIN PASSWORD '${KNOWLEDGE_APP_PASSWORD}';
    END IF;
  END \$\$;

  -- schema（迁移由 control-api cmd/migrate 负责建表；此处预建空 schema）
  CREATE SCHEMA IF NOT EXISTS control AUTHORIZATION ${POSTGRES_USER};
  CREATE SCHEMA IF NOT EXISTS knowledge AUTHORIZATION ${POSTGRES_USER};

  -- schema 使用权限：应用角色需 USAGE 才能访问 schema 内对象
  -- （ALTER DEFAULT PRIVILEGES 只授表/序列，不含 schema 本身）
  GRANT USAGE ON SCHEMA control TO control_app;
  GRANT USAGE ON SCHEMA knowledge TO knowledge_app;

  -- 默认权限：admin 在 control/knowledge 建的表/序列，应用角色可用
  ALTER DEFAULT PRIVILEGES FOR ROLE ${POSTGRES_USER} IN SCHEMA control GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO control_app;
  ALTER DEFAULT PRIVILEGES FOR ROLE ${POSTGRES_USER} IN SCHEMA control GRANT USAGE, SELECT ON SEQUENCES TO control_app;
  ALTER DEFAULT PRIVILEGES FOR ROLE ${POSTGRES_USER} IN SCHEMA knowledge GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO knowledge_app;
  ALTER DEFAULT PRIVILEGES FOR ROLE ${POSTGRES_USER} IN SCHEMA knowledge GRANT USAGE, SELECT ON SEQUENCES TO knowledge_app;

  -- 扩展（P1：pgcrypto；knowledge 的 vector 由 P3 迁移创建）
  CREATE EXTENSION IF NOT EXISTS pgcrypto;
EOSQL
