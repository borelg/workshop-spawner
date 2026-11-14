#!/bin/bash
# Uso: ./new_workshop.sh <nome>   (nella cartella del progetto)
set -e
NOME="$1"
cat > workshop.yaml << EOF
name: $NOME
base: ubuntu@24.04
sdks:
  - name: opencode
EOF
grep -qx ".workshop.lock" .gitignore 2>/dev/null || echo ".workshop.lock" >> .gitignore
workshop launch
workshop stop "$NOME"
workshop remount "$NOME/opencode:opencode-config" ~/.config/opencode-workshop
workshop start "$NOME"
workshop info "$NOME" | grep -A2 opencode-config
echo "Pronto: workshop shell, poi cd /project && opencode"
